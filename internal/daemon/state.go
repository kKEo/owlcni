package daemon

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/kKEo/owlcni/pkg/iface"
	"github.com/kKEo/owlcni/pkg/ipam"
	"github.com/kKEo/owlcni/pkg/observe"
	"github.com/kKEo/owlcni/pkg/route"
)

// State is what the agent knows about its node. GET /state returns it; it
// is the read-only view owlctl builds on.
type State struct {
	Node    string `json:"node"`
	Version string `json:"version"`
	PodCIDR string `json:"pod_cidr"`
	Bridge  string `json:"bridge"`
	// Leases are the pod addresses in use, Attachments the interfaces built
	// for them. A pod has one of each.
	Leases      []ipam.Lease        `json:"leases"`
	Attachments []*iface.Attachment `json:"attachments"`
	// Routes are the routes to the other nodes' pods: Wanted from the
	// cluster's node list, Installed from the kernel. They should match.
	Routes struct {
		Wanted    []route.NodeRoute `json:"wanted"`
		Installed []route.NodeRoute `json:"installed"`
	} `json:"routes"`
	// Errors lists what could not be read; the rest is still shown.
	Errors []string `json:"errors,omitempty"`
}

// stateServer serves /metrics, /healthz and /state.
type stateServer struct {
	node, version, podCIDR, bridge string
	alloc                          ipam.Allocator
	records                        iface.Records
	router                         route.Router
	metrics                        *observe.Metrics

	mu     sync.Mutex
	wanted []route.NodeRoute
}

func (s *stateServer) setWanted(r []route.NodeRoute) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wanted = r
}

func (s *stateServer) state(ctx context.Context) State {
	st := State{Node: s.node, Version: s.version, PodCIDR: s.podCIDR, Bridge: s.bridge}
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
	st.Routes.Installed, err = s.router.List(ctx)
	note("installed routes", err)
	s.mu.Lock()
	st.Routes.Wanted = s.wanted
	s.mu.Unlock()
	return st
}

func (s *stateServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(s.metrics.Registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(s.state(r.Context()))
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
