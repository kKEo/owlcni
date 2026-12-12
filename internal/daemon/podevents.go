package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

	"github.com/kKEo/owlcni/pkg/agent"
	"github.com/kKEo/owlcni/pkg/cni"
)

// podEvents wraps a Handler and tells Kubernetes what happened to a pod's
// network, as an Event on the Pod. That is where people look first:
// `kubectl describe pod` shows it, with the trace ID to dig deeper.
//
// Only ADD and a failed DEL are reported. CHECK and STATUS are routine, and
// after a good DEL the pod is gone.
type podEvents struct {
	next   agent.Handler
	client kubernetes.Interface
	node   string
	// post is replaced in tests, which want the event before they go on.
	async bool
}

func (p *podEvents) Handle(ctx context.Context, req agent.Request) agent.Response {
	resp := p.next.Handle(ctx, req)
	ev := p.eventFor(req, resp)
	if ev == nil {
		return resp
	}
	send := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := p.client.CoreV1().Events(ev.Namespace).Create(ctx, ev, metav1.CreateOptions{}); err != nil {
			slog.Warn("could not post an Event on the pod; the call itself is not affected. Check that the agent's ServiceAccount may create events (deploy/owlcni.yaml)",
				"pod", ev.InvolvedObject.Namespace+"/"+ev.InvolvedObject.Name, "error", err)
		}
	}
	if p.async {
		// The pod's network must not wait for the API server.
		go send()
	} else {
		send()
	}
	return resp
}

func (p *podEvents) eventFor(req agent.Request, resp agent.Response) *corev1.Event {
	pod := cni.PodFromArgs(req.Args)
	if pod.Name == "" || pod.Namespace == "" {
		return nil
	}
	trace := ""
	if resp.TraceID != "" {
		trace = " Trace " + resp.TraceID + "."
	}
	var kind, reason, message string
	switch {
	case req.Verb == "ADD" && resp.Error == nil:
		kind, reason = corev1.EventTypeNormal, "NetworkAttached"
		message = fmt.Sprintf("OwlCNI connected the pod on node %s: %s.%s", p.node, describeResult(resp.Stdout), trace)
	case req.Verb == "ADD":
		kind, reason = corev1.EventTypeWarning, "NetworkFailed"
		message = fmt.Sprintf("OwlCNI could not connect the pod on node %s: %s (%s)%s", p.node, resp.Error.Msg, resp.Error.Details, trace)
	case req.Verb == "DEL" && resp.Error != nil:
		kind, reason = corev1.EventTypeWarning, "NetworkCleanupFailed"
		message = fmt.Sprintf("OwlCNI could not remove the pod's network on node %s: %s (%s)%s", p.node, resp.Error.Msg, resp.Error.Details, trace)
	default:
		return nil
	}
	now := metav1.Now()
	return &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{GenerateName: pod.Name + ".owlcni-", Namespace: pod.Namespace},
		InvolvedObject: corev1.ObjectReference{
			Kind: "Pod", APIVersion: "v1", Namespace: pod.Namespace, Name: pod.Name, UID: types.UID(pod.UID),
		},
		Type:           kind,
		Reason:         reason,
		Message:        message,
		Source:         corev1.EventSource{Component: "owlcni-agent", Host: p.node},
		FirstTimestamp: now,
		LastTimestamp:  now,
		Count:          1,
	}
}

// describeResult says in one line what an ADD result holds.
func describeResult(stdout string) string {
	var r struct {
		Interfaces []struct {
			Name    string `json:"name"`
			Sandbox string `json:"sandbox"`
		} `json:"interfaces"`
		IPs []struct {
			Address string `json:"address"`
			Gateway string `json:"gateway"`
		} `json:"ips"`
	}
	if json.Unmarshal([]byte(stdout), &r) != nil || len(r.IPs) == 0 {
		return "no address in the result"
	}
	out := "address " + r.IPs[0].Address + ", gateway " + r.IPs[0].Gateway
	for _, i := range r.Interfaces {
		if i.Sandbox == "" {
			out += ", " + i.Name
		}
	}
	return out
}
