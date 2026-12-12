package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/kKEo/owlcni/internal/api"
	"github.com/kKEo/owlcni/pkg/agent"
	"github.com/kKEo/owlcni/pkg/cni"
	"github.com/kKEo/owlcni/pkg/iface"
	"github.com/kKEo/owlcni/pkg/ipam"
	"github.com/kKEo/owlcni/pkg/observe"
	"github.com/kKEo/owlcni/pkg/route"
)

// DefaultEventLimit is how many events GET /events returns when the request
// does not say.
const DefaultEventLimit = 200

// stateServer serves /metrics, /healthz and the read-only API in
// internal/api.
type stateServer struct {
	node, version, podCIDR, bridge string
	routing                        string
	alloc                          ipam.Allocator
	records                        iface.Records
	router                         route.Router
	metrics                        *observe.Metrics
	// eventLog is the file the agent's events go to.
	eventLog string
	// inspect reads an attachment's live state from the kernel.
	inspect func(ctx context.Context, containerID, ifName, netns string) (*iface.State, error)
	// conf is the plugin config of this node, as the agent wrote it; a dry
	// run uses the same one.
	conf cni.NetConf

	mu     sync.Mutex
	wanted []route.NodeRoute
}

func (s *stateServer) setWanted(r []route.NodeRoute) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wanted = r
}

func (s *stateServer) routes(ctx context.Context) (api.Routes, error) {
	var r api.Routes
	var err error
	r.Module = s.routing
	r.Installed, err = s.router.List(ctx)
	s.mu.Lock()
	r.Wanted = s.wanted
	s.mu.Unlock()
	return r, err
}

func (s *stateServer) state(ctx context.Context) api.State {
	st := api.State{Node: s.node, Version: s.version, PodCIDR: s.podCIDR, Bridge: s.bridge}
	note := func(what string, err error) {
		if err != nil {
			st.Errors = append(st.Errors, what+": "+err.Error())
		}
	}
	var err error
	st.Leases, err = s.alloc.List(ctx)
	note("leases", err)
	st.Attachments, err = s.records.List()
	note("attachment records", err)
	st.Routes, err = s.routes(ctx)
	note("installed routes", err)
	return st
}

// pod builds the report for one pod. found is false when no lease on this
// node belongs to the pod.
func (s *stateServer) pod(ctx context.Context, pod string) (report api.PodReport, found bool) {
	r := api.PodReport{Node: s.node, Pod: pod, PodCIDR: s.podCIDR, Differences: []string{}, Steps: []observe.Event{}}
	note := func(what string, err error) {
		if err != nil {
			r.Errors = append(r.Errors, what+": "+err.Error())
		}
	}
	leases, err := s.alloc.List(ctx)
	note("leases", err)
	for i := range leases {
		if leases[i].Pod == pod {
			r.Lease = &leases[i]
		}
	}
	if r.Lease == nil {
		return r, false
	}
	id, ifName := r.Lease.ContainerID, r.Lease.IfName

	r.Attachment, err = s.records.Load(id, ifName)
	note("attachment record", err)
	netns := ""
	if r.Attachment != nil {
		netns = r.Attachment.Netns
	}
	if s.inspect != nil {
		r.Live, err = s.inspect(ctx, id, ifName, netns)
		note("live state", err)
	}
	switch {
	case r.Attachment == nil:
		r.Differences = append(r.Differences, "the pod has a lease but no attachment record: an ADD stopped half-way, or the record was deleted")
	case r.Live != nil:
		r.Differences = append(r.Differences, iface.Verify(r.Attachment, r.Live)...)
		if want := (&net.IPNet{IP: r.Lease.IP, Mask: maskOf(r.Attachment.Address)}).String(); want != r.Attachment.Address {
			r.Differences = append(r.Differences, fmt.Sprintf("the lease says %s, the record says %s", want, r.Attachment.Address))
		}
	}
	r.Routes, err = s.routes(ctx)
	note("installed routes", err)

	// The steps of the ADD that built this attachment: the newest ADD for
	// this container in the event log.
	events, err := observe.ReadEvents(s.eventLog, 0, func(e observe.Event) bool {
		return e.Verb == "ADD" && e.ContainerID == id && e.Result != observe.ResultDryRun
	})
	note("event log", err)
	if len(events) > 0 {
		r.TraceID = events[len(events)-1].TraceID
		for _, e := range events {
			if e.TraceID == r.TraceID {
				r.Steps = append(r.Steps, e)
			}
		}
	}
	return r, true
}

// maskOf returns the mask of an address in CIDR form, or nil.
func maskOf(cidr string) net.IPMask {
	_, n, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil
	}
	return n.Mask
}

func (s *stateServer) events(pod, trace, verb string, limit int) (api.Events, error) {
	if limit <= 0 {
		limit = DefaultEventLimit
	}
	events, err := observe.ReadEvents(s.eventLog, limit, func(e observe.Event) bool {
		return (pod == "" || e.Pod == pod) && (trace == "" || e.TraceID == trace) && (verb == "" || e.Verb == verb)
	})
	if events == nil {
		events = []observe.Event{}
	}
	return api.Events{Node: s.node, Events: events}, err
}

// dryRun runs ADD for a pod that does not exist, in explain mode: the real
// verb logic and the real modules, with every change skipped. Its steps go
// to memory, not to the node's event log or its metrics.
func (s *stateServer) dryRun(ctx context.Context, pod string) (api.DryRun, error) {
	out := api.DryRun{Node: s.node, Pod: pod, Steps: []observe.Event{}}
	stdin, err := cni.Stdin(s.conf)
	if err != nil {
		return out, err
	}
	sink := &observe.MemorySink{}
	rec, err := observe.New(ctx, observe.Config{Node: s.node, Sink: sink})
	if err != nil {
		return out, err
	}
	defer rec.Shutdown(ctx)

	ns, name, _ := cut(pod)
	resp := (&cni.Handler{Recorder: rec, Node: s.node}).Handle(ctx, agent.Request{
		Verb:        "ADD",
		ContainerID: "dry-run",
		IfName:      "eth0",
		Args:        "K8S_POD_NAMESPACE=" + ns + ";K8S_POD_NAME=" + name,
		Stdin:       string(stdin),
		Explain:     true,
	})
	out.Steps = append(out.Steps, sink.Events()...)
	out.Result, out.Error = resp.Stdout, resp.Error
	return out, nil
}

// cut splits "namespace/name".
func cut(pod string) (ns, name string, ok bool) {
	for i := 0; i < len(pod); i++ {
		if pod[i] == '/' {
			return pod[:i], pod[i+1:], true
		}
	}
	return "", pod, false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func (s *stateServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(s.metrics.Registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.state(r.Context()))
	})
	mux.HandleFunc("GET /pods/{namespace}/{name}", func(w http.ResponseWriter, r *http.Request) {
		pod := r.PathValue("namespace") + "/" + r.PathValue("name")
		report, found := s.pod(r.Context(), pod)
		if !found {
			writeJSON(w, http.StatusNotFound, api.Problem{Message: fmt.Sprintf(
				"OwlCNI on node %s has no address leased to pod %s. Either the pod runs on another node (see `kubectl get pod -o wide`), it uses the node's own network (hostNetwork), or its ADD has not happened yet or failed (see `kubectl describe pod`)",
				s.node, pod)})
			return
		}
		writeJSON(w, http.StatusOK, report)
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, err := strconv.Atoi(q.Get("limit"))
		if q.Get("limit") != "" && (err != nil || limit < 1) {
			writeJSON(w, http.StatusBadRequest, api.Problem{Message: "limit must be a number above 0, for example ?limit=50"})
			return
		}
		events, err := s.events(q.Get("pod"), q.Get("trace"), q.Get("verb"), limit)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, api.Problem{Message: fmt.Sprintf(
				"the agent on node %s could not read its event log %s: check that the file is readable inside the agent's pod. (%v)", s.node, s.eventLog, err)})
			return
		}
		writeJSON(w, http.StatusOK, events)
	})
	mux.HandleFunc("GET /dry-run", func(w http.ResponseWriter, r *http.Request) {
		pod := r.URL.Query().Get("pod")
		if pod == "" {
			pod = "default/dry-run"
		}
		if _, _, ok := cut(pod); !ok {
			writeJSON(w, http.StatusBadRequest, api.Problem{Message: "pod must be namespace/name, for example ?pod=default/web-1"})
			return
		}
		out, err := s.dryRun(r.Context(), pod)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, api.Problem{Message: fmt.Sprintf(
				"the agent on node %s could not set up the dry run; its log may say more (`kubectl -n owlcni-system logs`). (%v)", s.node, err)})
			return
		}
		writeJSON(w, http.StatusOK, out)
	})
	return mux
}

// serve answers on l until ctx ends.
func (s *stateServer) serve(ctx context.Context, l net.Listener) error {
	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return srv.Shutdown(stop)
	}
}
