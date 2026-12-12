package ctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/kKEo/owlcni/internal/api"
)

// Cluster is what owlctl needs from a cluster. Tests use a fake.
type Cluster interface {
	// NodeOfPod returns the node a pod runs on.
	NodeOfPod(ctx context.Context, namespace, name string) (string, error)
	// Nodes returns the names of all nodes, sorted.
	Nodes(ctx context.Context) ([]string, error)
	// Agent sends GET path (with query) to the agent on a node and decodes
	// the JSON answer into into.
	Agent(ctx context.Context, node, path string, query url.Values, into any) error
}

// AdviceError is an error whose message already says what to do. Run prints
// it as it is; any other error gets a general hint added.
type AdviceError struct {
	Advice string
	Cause  error
}

func (e *AdviceError) Error() string {
	// "not found" adds nothing to a sentence that says what is missing.
	if e.Cause == nil || e.Cause == ErrNotFound {
		return e.Advice
	}
	return fmt.Sprintf("%s (%v)", e.Advice, e.Cause)
}

func (e *AdviceError) Unwrap() error { return e.Cause }

// ErrNotFound marks an AdviceError for something that does not exist.
var ErrNotFound = errors.New("not found")

type kube struct {
	client  kubernetes.Interface
	context string
}

// Connect opens the cluster of a kubeconfig. Empty kubeconfig and context
// mean what kubectl would use: $KUBECONFIG or ~/.kube/config, and the
// current context.
func Connect(kubeconfig, kubeContext string) (Cluster, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = kubeconfig
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules,
		&clientcmd.ConfigOverrides{CurrentContext: kubeContext}).ClientConfig()
	if err != nil {
		return nil, &AdviceError{
			Advice: "owlctl found no usable kubeconfig: check `kubectl config get-contexts`, pass --context (the lab's is kind-owlcni) or --kubeconfig, or run `make lab` to create the lab",
			Cause:  err,
		}
	}
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, &AdviceError{Advice: "owlctl could not set up a Kubernetes client from the kubeconfig", Cause: err}
	}
	return &kube{client: client, context: kubeContext}, nil
}

func (k *kube) unreachable(err error) error {
	return &AdviceError{
		Advice: "owlctl cannot reach the cluster's API server: check that the cluster is running (`kubectl get nodes`, `make lab-status`) and that --context names it",
		Cause:  err,
	}
}

func (k *kube) NodeOfPod(ctx context.Context, namespace, name string) (string, error) {
	pod, err := k.client.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return "", &AdviceError{
			Advice: fmt.Sprintf("there is no pod %q in namespace %q: check the name with `kubectl get pods -A`, and pass the namespace with -n", name, namespace),
			Cause:  ErrNotFound,
		}
	case err != nil:
		return "", k.unreachable(err)
	case pod.Spec.NodeName == "":
		return "", &AdviceError{Advice: fmt.Sprintf(
			"pod %s/%s is not on a node yet (phase %s), so no CNI call was made for it: `kubectl describe pod -n %s %s` says why it is not scheduled",
			namespace, name, pod.Status.Phase, namespace, name)}
	case pod.Spec.HostNetwork:
		return "", &AdviceError{Advice: fmt.Sprintf(
			"pod %s/%s uses the network of its node %s (hostNetwork: true): no CNI plugin is called for such a pod, so OwlCNI built nothing for it",
			namespace, name, pod.Spec.NodeName)}
	}
	return pod.Spec.NodeName, nil
}

func (k *kube) Nodes(ctx context.Context) ([]string, error) {
	list, err := k.client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, k.unreachable(err)
	}
	var names []string
	for _, n := range list.Items {
		names = append(names, n.Name)
	}
	sort.Strings(names)
	return names, nil
}

func (k *kube) Agent(ctx context.Context, node, path string, query url.Values, into any) error {
	// The API server forwards this to <node address>:9477. It is how
	// `kubectl get --raw /api/v1/nodes/<node>:9477/proxy/state` works too.
	req := k.client.CoreV1().RESTClient().Get().
		AbsPath("/api/v1/nodes/" + node + ":" + strconv.Itoa(api.Port) + "/proxy/" + path)
	for key, values := range query {
		for _, v := range values {
			req = req.Param(key, v)
		}
	}
	res := req.Do(ctx)
	raw, err := res.Raw()
	if err != nil {
		// The agent's own explanation, when it sent one.
		var p api.Problem
		if json.Unmarshal(raw, &p) == nil && p.Message != "" {
			cause := err
			if apierrors.IsNotFound(err) {
				cause = ErrNotFound
			}
			return &AdviceError{Advice: p.Message, Cause: cause}
		}
		switch {
		case apierrors.IsNotFound(err):
			return &AdviceError{
				Advice: fmt.Sprintf("the OwlCNI agent on node %s does not know %q: owlctl and the agent are probably different versions; reinstall with `make lab-install`", node, "/"+path),
				Cause:  err,
			}
		case apierrors.IsForbidden(err):
			return &AdviceError{
				Advice: "your Kubernetes user may not use the node proxy, which owlctl needs to read an agent: ask for `get` on `nodes/proxy`, or use the lab's admin context kind-owlcni",
				Cause:  err,
			}
		}
		return &AdviceError{
			Advice: fmt.Sprintf("the OwlCNI agent on node %s does not answer: check that its pod is Running with `kubectl -n owlcni-system get pods -o wide` and read its log with `make lab-logs NODE=%s`", node, node),
			Cause:  err,
		}
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return &AdviceError{
			Advice: fmt.Sprintf("the answer of the agent on node %s is not what owlctl expects: owlctl and the agent are probably different versions; reinstall with `make lab-install`", node),
			Cause:  err,
		}
	}
	return nil
}
