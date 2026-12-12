package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/kKEo/owlcni/pkg/agent"
	"github.com/kKEo/owlcni/pkg/cni"
	"github.com/kKEo/owlcni/pkg/iface"
	"github.com/kKEo/owlcni/pkg/ipam"
	"github.com/kKEo/owlcni/pkg/observe"
	"github.com/kKEo/owlcni/pkg/route"
)

// Options is the agent's configuration. cmd/owlcni-agent fills it from flags
// and environment variables.
type Options struct {
	// Node is the name of the node this agent runs on (the DaemonSet passes
	// spec.nodeName).
	Node string
	// Version is shown in the log and the state API.
	Version string
	// PluginSource is the plugin binary inside the agent's image.
	PluginSource string
	// CNIBinDir and CNIConfDir are the node's directories for CNI plugins
	// and configs, as the runtime is configured to read them.
	CNIBinDir, CNIConfDir string
	// Socket is where the plugin reaches the agent.
	Socket string
	// DataDir holds leases and attachment records; EventLog the events.
	DataDir, EventLog string
	// Bridge is the node bridge; MTU its MTU and the pods' (0 = default).
	Bridge string
	MTU    int
	// ClusterCIDR is the pod range of the whole cluster. Traffic from pods
	// to anywhere else leaves with the node's address. Empty: the agent
	// writes no NAT rules, and pods reach only the cluster.
	ClusterCIDR string
	// OTLPEndpoint is where spans go, for example http://172.18.0.2:4318.
	// Empty: spans are not exported.
	OTLPEndpoint string
	// FailStep is the lab's fault switch: the step with this name fails.
	FailStep string
	// Routing picks how pods reach other nodes: RoutingStatic (one plain
	// route per node; all nodes must share one L2 segment) or RoutingVXLAN
	// (a tunnel; works across routers, costs 50 bytes per packet).
	Routing string
	// HTTPAddr is where /metrics, /healthz and /state are served.
	HTTPAddr string
	// RouteResync is how often the routes are compared with the cluster
	// even when no node changed.
	RouteResync time.Duration
	// PodCIDRWait is how long to wait for the node to get its pod range.
	PodCIDRWait time.Duration
}

// The routing modules an agent can run.
const (
	RoutingStatic = "static"
	RoutingVXLAN  = "vxlan"
)

// Run is the agent. It returns when ctx ends or when something it cannot
// work without fails; the error says what to do.
func Run(ctx context.Context, client kubernetes.Interface, o Options) error {
	metrics := observe.NewMetrics()
	rec, err := observe.New(ctx, observe.Config{
		OTLPEndpoint:  o.OTLPEndpoint,
		Node:          o.Node,
		Sink:          observe.FileSink{Path: o.EventLog},
		Metrics:       metrics,
		ExportTimeout: 5 * time.Second,
	})
	if err != nil {
		return fmt.Errorf("the trace endpoint %q cannot be used: set OWLCNI_OTLP_ENDPOINT to a URL like http://host:4318, or leave it empty to switch trace export off: %w", o.OTLPEndpoint, err)
	}
	// The agent sends spans in the background; this last flush sends what
	// is still waiting when the agent stops.
	defer rec.Shutdown(context.Background())

	// 1. The node's own pod range. Kubernetes assigns it (.spec.podCIDR)
	// shortly after the node registers.
	if o.Routing == "" {
		o.Routing = RoutingStatic
	}
	if o.Routing != RoutingStatic && o.Routing != RoutingVXLAN {
		return fmt.Errorf("unknown routing module %q: set OWLCNI_ROUTING to %q or %q", o.Routing, RoutingStatic, RoutingVXLAN)
	}
	podCIDR, nodeIP, err := waitForPodCIDR(ctx, client, o.Node, o.PodCIDRWait)
	if err != nil {
		return err
	}
	_, subnet, err := net.ParseCIDR(podCIDR)
	if err != nil {
		return fmt.Errorf("node %s has the pod range %q, which is not a CIDR; look at `kubectl get node %s -o yaml`: %w", o.Node, podCIDR, o.Node, err)
	}
	alloc, err := ipam.NewFile(o.DataDir+"/ipam", subnet)
	if err != nil {
		return fmt.Errorf("the pod range %s of node %s cannot be used: %w", podCIDR, o.Node, err)
	}
	slog.Info("node", "name", o.Node, "podCIDR", podCIDR, "address", nodeIP, "routing", o.Routing)

	// 2. The node itself: forwarding and address translation.
	if err := setUpNode(ctx, rec, o); err != nil {
		return err
	}

	// 3. The plugin binary, where the runtime looks for it.
	bin, err := InstallPlugin(o.PluginSource, o.CNIBinDir)
	if err != nil {
		return fmt.Errorf("%w. Check that the DaemonSet mounts the node's %s and that the agent runs as root", err, o.CNIBinDir)
	}
	slog.Info("installed the plugin", "path", bin)

	// 4. The socket the plugin calls.
	l, err := agent.Listen(o.Socket)
	if err != nil {
		return fmt.Errorf("%w. Check that the DaemonSet mounts the node's directory of %s and that no other agent runs on this node", err, o.Socket)
	}
	var handler agent.Handler = &cni.Handler{Recorder: rec, Node: o.Node}
	if client != nil {
		handler = &podEvents{next: handler, client: client, node: o.Node, async: true}
	}
	errs := make(chan error, 3)
	go func() { errs <- agent.Serve(ctx, l, handler) }()
	slog.Info("serving CNI calls", "socket", o.Socket)

	// 5. Routes to the other nodes, kept in step with the cluster.
	router, mtu, err := newRouter(ctx, rec, o, podCIDR, nodeIP)
	if err != nil {
		return err
	}
	conf := cni.NetConf{
		AgentSocket: o.Socket,
		Subnet:      podCIDR,
		Bridge:      o.Bridge,
		MTU:         mtu,
		DataDir:     o.DataDir,
		FailStep:    o.FailStep,
	}
	state := &stateServer{
		node: o.Node, version: o.Version, podCIDR: podCIDR, bridge: o.Bridge, routing: o.Routing,
		alloc: alloc, records: iface.Records{Dir: o.DataDir + "/ifaces"}, router: router, metrics: metrics,
		eventLog: o.EventLog, inspect: iface.New(o.DataDir + "/ifaces").Inspect, conf: conf,
	}
	routes, factory, err := newRouteController(client, o.Node, router, state.setWanted)
	if err != nil {
		return err
	}
	factory.Start(ctx.Done())
	ready := make(chan error, 1)
	go routes.run(ctx, o.RouteResync, ready)
	if err := <-ready; err != nil {
		// Not fatal: pods on this node still work, and the next sync may
		// succeed. A node that never becomes Ready would hide the reason.
		slog.Error("the first sync of routes to other nodes failed; pods on this node may not reach pods elsewhere until a later sync succeeds. Check `kubectl get nodes -o wide` and `ip route` on the node",
			"error", err)
	}

	// 6. Metrics and the state API.
	hl, err := net.Listen("tcp", o.HTTPAddr)
	if err != nil {
		return fmt.Errorf("cannot listen on %s for metrics and state: another program on the node uses the port; set OWLCNI_HTTP_ADDR to a free one: %w", o.HTTPAddr, err)
	}
	go func() { errs <- state.serve(ctx, hl) }()
	slog.Info("serving /metrics, /healthz and the state API", "addr", o.HTTPAddr)

	// 7. Last, the config. The runtime reports the node's network as ready
	// as soon as this file exists, so everything above must work first.
	confPath, err := InstallConfig(o.CNIConfDir, conf)
	if err != nil {
		return fmt.Errorf("%w. Check that the DaemonSet mounts the node's %s", err, o.CNIConfDir)
	}
	slog.Info("wrote the CNI config; the node can run pods now", "path", confPath)
	if o.FailStep != "" {
		slog.Warn("FAULT SWITCH ON: this step fails on purpose in every call; unset OWLCNI_FAIL_STEP to switch it off", "step", o.FailStep)
	}

	// The config stays when the agent stops. The plugin then answers STATUS
	// with "the agent is not running", the kubelet marks the node NotReady
	// with that message, and DEL for pods that go away is retried until the
	// agent is back.
	select {
	case <-ctx.Done():
		slog.Info("stopping")
		return nil
	case err := <-errs:
		if err == nil || errors.Is(err, context.Canceled) {
			return nil
		}
		return fmt.Errorf("a server of the agent stopped: %w", err)
	}
}

// setUpNode switches forwarding on and writes the NAT rules, as one traced
// task. Both are needed before the first pod.
func setUpNode(ctx context.Context, rec *observe.Recorder, o Options) error {
	node := &route.Node{Recorder: rec}
	ctx, end := rec.StartTask(ctx, "NODE SETUP")
	err := node.EnableForwarding(ctx)
	if err != nil {
		err = fmt.Errorf("could not switch on packet forwarding: the agent's container must be privileged (see deploy/owlcni.yaml): %w", err)
	}
	if err == nil && o.ClusterCIDR != "" {
		if err = node.ApplyNAT(ctx, route.NAT{Bridge: o.Bridge, ClusterCIDR: o.ClusterCIDR}); err != nil {
			err = fmt.Errorf("could not write the NAT rules: the agent's image must contain `nft`, its container must be privileged, and OWLCNI_CLUSTER_CIDR must be the cluster's pod range such as 10.244.0.0/16: %w", err)
		}
	}
	end(err)
	if err == nil && o.ClusterCIDR == "" {
		slog.Warn("OWLCNI_CLUSTER_CIDR is not set: no NAT rules were written, so pods cannot reach addresses outside the cluster and Services with a backend on the same node will not answer. Set it to the cluster's pod range, for example 10.244.0.0/16")
	}
	return err
}

// newRouter builds the routing module the options ask for, and returns the
// MTU the pods must get with it (0 means the default).
func newRouter(ctx context.Context, rec *observe.Recorder, o Options, podCIDR, nodeIP string) (route.Router, int, error) {
	if o.Routing == RoutingVXLAN {
		if nodeIP == "" {
			return nil, 0, fmt.Errorf("node %s has no InternalIP in its status, which the VXLAN tunnel needs as its local address: look at `kubectl get node %s -o wide`, or use OWLCNI_ROUTING=%s", o.Node, o.Node, RoutingStatic)
		}
		vx := route.NewVXLAN(route.VXLANConfig{NodeIP: nodeIP, PodCIDR: podCIDR})
		vx.Recorder = rec
		mtu := o.MTU
		if mtu == 0 {
			// A tunnelled packet is 50 bytes longer than what the pod
			// sent, and must still fit through the node's interface.
			_, uplinkMTU, err := route.Uplink(nodeIP)
			if err != nil {
				return nil, 0, fmt.Errorf("the VXLAN module could not find this node's interface: %w", err)
			}
			mtu = uplinkMTU - route.VXLANOverhead
		}
		return vx, mtu, nil
	}
	// A node that ran VXLAN before keeps nothing of the tunnel.
	taskCtx, end := rec.StartTask(ctx, "ROUTES")
	err := route.RemoveVXLANDevice(taskCtx, rec)
	end(err)
	if err != nil {
		return nil, 0, fmt.Errorf("could not remove the tunnel interface %s that an earlier run with OWLCNI_ROUTING=%s left: delete it with `ip link del %s` on the node: %w", route.VXLANDevice, RoutingVXLAN, route.VXLANDevice, err)
	}
	st := route.NewStatic()
	st.Recorder = rec
	return st, o.MTU, nil
}

// waitForPodCIDR reads the pod range Kubernetes gave this node, and the
// node's address (which may be empty).
func waitForPodCIDR(ctx context.Context, client kubernetes.Interface, node string, wait time.Duration) (podCIDR, nodeIP string, err error) {
	deadline := time.Now().Add(wait)
	var lastErr error
	for {
		n, err := client.CoreV1().Nodes().Get(ctx, node, metav1.GetOptions{})
		if err == nil && n.Spec.PodCIDR != "" {
			return n.Spec.PodCIDR, internalIP(n), nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return "", "", ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	if lastErr != nil {
		return "", "", fmt.Errorf("could not read node %q from the API server: check that OWLCNI_NODE_NAME is the node's name, that kube-proxy runs on this node, and that the agent's ServiceAccount may get nodes (deploy/owlcni.yaml): %w", node, lastErr)
	}
	return "", "", fmt.Errorf("node %q has no pod range (.spec.podCIDR) after %s: the controller manager must run with --allocate-node-cidrs=true and a --cluster-cidr; in kind, set networking.podSubnet in the cluster config", node, wait)
}
