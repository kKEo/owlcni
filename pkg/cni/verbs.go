package cni

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"

	"github.com/containernetworking/cni/pkg/types"
	current "github.com/containernetworking/cni/pkg/types/100"
	"github.com/containernetworking/cni/pkg/version"
	"go.opentelemetry.io/otel/propagation"

	"github.com/kKEo/owlcni/pkg/agent"
	"github.com/kKEo/owlcni/pkg/iface"
	"github.com/kKEo/owlcni/pkg/ipam"
	"github.com/kKEo/owlcni/pkg/observe"
)

// Error codes of OwlCNI's own. The spec reserves 0-99 for itself and leaves
// 100 and above to plugins (SPEC.md, Section 5).
const (
	// ErrNoAddress: every address of the node's subnet is leased.
	ErrNoAddress uint = 100
	// ErrInterfaceExists: ADD was called for an interface the pod already has.
	ErrInterfaceExists uint = 101
	// ErrPlumbing: creating or removing the bridge, veth pair, address or route failed.
	ErrPlumbing uint = 102
	// ErrCheckFailed: CHECK found the pod's networking different from what ADD built.
	ErrCheckFailed uint = 103
)

// Plumber is the part of pkg/iface the verbs need. It is an interface so that
// the verb logic can be tested on any system, without root, against a fake.
type Plumber interface {
	Attach(ctx context.Context, req iface.Request) (*iface.Attachment, error)
	Detach(ctx context.Context, containerID, ifName string) error
	Inspect(ctx context.Context, containerID, ifName, netns string) (*iface.State, error)
	Record(containerID, ifName string) (*iface.Attachment, error)
	// Attachments lists every record; GC walks it.
	Attachments() ([]*iface.Attachment, error)
}

// newPlumber is replaced in tests.
var newPlumber = func(dir string, rec *observe.Recorder) Plumber {
	p := iface.New(dir)
	p.Recorder = rec
	return p
}

// newRecorder is replaced in tests that want to look at the spans.
var newRecorder = observe.New

// Handler does the work of the CNI verbs. It is used in two places: the
// agent serves one Handler on its socket for the life of the node, and a
// plugin that has no agent (no "agentSocket" in its config) runs one for the
// single call it lives for.
type Handler struct {
	// Recorder records every call, when it is set: the agent has one for
	// all calls, so that spans are sent in the background and the metrics
	// add up. When it is nil, each call builds a Recorder from its config
	// and sends its spans before it answers.
	Recorder *observe.Recorder
	// Node is this node's name, for the traces. Empty means the host name.
	Node string
}

var _ agent.Handler = (*Handler)(nil)

// Handle runs one CNI call and returns what the plugin must print.
func (h *Handler) Handle(ctx context.Context, req agent.Request) agent.Response {
	var out bytes.Buffer
	var traceID string
	var err error
	switch req.Verb {
	case "ADD":
		traceID, err = h.traced(ctx, req, func(ctx context.Context, n *network) error { return add(ctx, n, req, &out) })
	case "DEL":
		traceID, err = h.traced(ctx, req, func(ctx context.Context, n *network) error { return del(ctx, n, req) })
	case "CHECK":
		traceID, err = h.traced(ctx, req, func(ctx context.Context, n *network) error { return check(ctx, n, req) })
	case "GC":
		traceID, err = h.traced(ctx, req, func(ctx context.Context, n *network) error { return gc(ctx, n, req) })
	case "STATUS":
		// The runtime polls STATUS every few seconds and it changes nothing,
		// so tracing it would only bury the interesting calls.
		_, cerr := open([]byte(req.Stdin))
		err = asError(cerr)
	default:
		err = types.NewError(types.ErrInvalidEnvironmentVariables,
			fmt.Sprintf("owlcni does not know the CNI verb %q: CNI_COMMAND must be ADD, DEL, CHECK, GC, STATUS or VERSION", req.Verb), "")
	}
	resp := agent.Response{Stdout: out.String(), TraceID: traceID}
	if err != nil {
		resp.Stdout = ""
		var cerr *types.Error
		if !errors.As(err, &cerr) {
			cerr = types.NewError(types.ErrInternal, "owlcni failed in an unexpected way; the detail below says where", err.Error())
		}
		resp.Error = cerr
	}
	return resp
}

// network is everything one call needs: the parsed config and the two
// modules that do the work.
type network struct {
	conf    *NetConf
	subnet  *net.IPNet
	alloc   *ipam.File
	plumber Plumber
}

func open(stdin []byte) (*network, *types.Error) {
	conf, cerr := ParseConfig(stdin)
	if cerr != nil {
		return nil, cerr
	}
	subnet, cerr := conf.PodSubnet()
	if cerr != nil {
		return nil, cerr
	}
	alloc, err := ipam.NewFile(conf.IPAMDir(), subnet)
	if err != nil {
		return nil, types.NewError(types.ErrInvalidNetworkConfig,
			"owlcni cannot use the configured subnet: fix \"subnet\" in /etc/cni/net.d/"+ConfigFileName,
			err.Error())
	}
	return &network{conf: conf, subnet: subnet, alloc: alloc, plumber: newPlumber(conf.IfaceDir(), nil)}, nil
}

// traced opens the network like open, starts the trace of this call and
// runs fn in it. Every step fn takes becomes a span of that trace and a line
// in the event log.
func (h *Handler) traced(ctx context.Context, req agent.Request, fn func(context.Context, *network) error) (traceID string, err error) {
	n, cerr := open([]byte(req.Stdin))
	if cerr != nil {
		return "", cerr
	}
	rec := h.Recorder
	if rec == nil {
		node := h.Node
		if node == "" {
			node, _ = os.Hostname()
		}
		rec, err = newRecorder(ctx, observe.Config{
			OTLPEndpoint: n.conf.OTLPEndpoint,
			Node:         node,
			Sink:         observe.FileSink{Path: n.conf.EventLog()},
		})
		if err != nil {
			// Observability must not stop a pod from getting its network: say
			// what is wrong and carry on without a recorder.
			fmt.Fprintf(os.Stderr, "owlcni: tracing is off for this call; check \"otlpEndpoint\" in the owlcni config (it must look like http://host:4318). (%v)\n", err)
			rec = nil
		}
		defer rec.Shutdown(context.Background())
	}
	n.alloc.Recorder = rec
	n.plumber = newPlumber(n.conf.IfaceDir(), rec)

	if req.Explain {
		ctx = observe.WithExplain(ctx)
	}
	if req.Traceparent != "" {
		// Whoever called the plugin has a trace of its own: join it.
		ctx = propagation.TraceContext{}.Extract(ctx, propagation.MapCarrier{"traceparent": req.Traceparent})
	}
	ctx, end := rec.StartCall(ctx, observe.Call{
		Verb:        req.Verb,
		Pod:         podName(req.Args),
		ContainerID: req.ContainerID,
		Netns:       req.Netns,
		IfName:      req.IfName,
		FailStep:    n.conf.FailStep,
	})
	traceID = observe.TraceID(ctx)
	err = fn(ctx, n)
	end(err)
	return traceID, err
}

// add gives the pod an address and connects it to the node bridge.
//
// The order matters for cleaning up: the address is taken first, and when the
// plumbing then fails, both are undone before the error is returned. The
// runtime sends DEL after a failed ADD anyway, but a plugin should not count
// on somebody else to tidy up.
func add(ctx context.Context, n *network, args agent.Request, out io.Writer) error {
	lease, err := n.alloc.Allocate(ctx, args.ContainerID, args.IfName, podName(args.Args))
	if errors.Is(err, ipam.ErrExhausted) {
		return types.NewError(ErrNoAddress,
			fmt.Sprintf("owlcni has no free pod address left in %s on this node: delete pods you do not need, or look for leases of pods that are gone with `ls %s`",
				n.subnet, n.conf.IPAMDir()),
			err.Error())
	}
	if err != nil {
		return types.NewError(types.ErrIOFailure,
			fmt.Sprintf("owlcni could not record a pod address: check that %s is writable and that the plugin runs as root", n.conf.IPAMDir()),
			err.Error())
	}

	att, err := n.plumber.Attach(ctx, iface.Request{
		ContainerID: args.ContainerID,
		IfName:      args.IfName,
		Netns:       args.Netns,
		Bridge:      n.conf.BridgeName(),
		Address:     &net.IPNet{IP: lease.IP, Mask: n.subnet.Mask},
		Gateway:     n.alloc.Gateway(),
		MTU:         n.conf.MTU,
	})
	if errors.Is(err, iface.ErrExists) {
		// The interface belongs to an attachment that is alive: its lease
		// and its veth pair must stay.
		return types.NewError(ErrInterfaceExists,
			fmt.Sprintf("the pod already has an interface named %s: the runtime must send DEL before it sends ADD again for the same container and interface", args.IfName),
			err.Error())
	}
	if err != nil {
		_ = n.plumber.Detach(ctx, args.ContainerID, args.IfName)
		_ = n.alloc.Release(ctx, args.ContainerID, args.IfName)
		return types.NewError(ErrPlumbing,
			fmt.Sprintf("owlcni could not connect the pod to bridge %s; nothing was left behind. Check the detail below, `ip link` on the node, and that the plugin runs as root", n.conf.BridgeName()),
			err.Error())
	}

	// The result lists every interface OwlCNI touched. "ips" points at the
	// pod's interface by its index in that list; that is how the runtime
	// learns the pod IP.
	_, defaultDst, _ := net.ParseCIDR("0.0.0.0/0")
	result := &current.Result{
		CNIVersion: current.ImplementedSpecVersion,
		Interfaces: []*current.Interface{
			{Name: att.Bridge.Name, Mac: att.Bridge.MAC},
			{Name: att.Host.Name, Mac: att.Host.MAC},
			{Name: att.Pod.Name, Mac: att.Pod.MAC, Sandbox: att.Pod.Sandbox},
		},
		IPs: []*current.IPConfig{{
			Interface: current.Int(2),
			Address:   net.IPNet{IP: lease.IP, Mask: n.subnet.Mask},
			Gateway:   n.alloc.Gateway(),
		}},
		Routes: []*types.Route{{Dst: *defaultDst, GW: n.alloc.Gateway()}},
	}
	// PrintResult converts to the version on input: a runtime that asked in
	// 1.0.0 must get 1.0.0 back.
	versioned, err := result.GetAsVersion(n.conf.CNIVersion)
	if err != nil {
		return types.NewError(types.ErrIncompatibleCNIVersion,
			fmt.Sprintf("owlcni cannot answer in CNI version %q: set cniVersion to one of %v in /etc/cni/net.d/%s", n.conf.CNIVersion, SupportedVersions, ConfigFileName),
			err.Error())
	}
	return versioned.PrintTo(out)
}

// del removes the pod's interface and frees its address. The spec wants
// DEL to succeed when there is nothing left to remove: the runtime repeats
// it, sends it after a failed ADD, and may have deleted the namespace first.
// Both steps always run, so one failure does not leak the other resource.
func del(ctx context.Context, n *network, args agent.Request) error {
	detachErr := n.plumber.Detach(ctx, args.ContainerID, args.IfName)
	releaseErr := n.alloc.Release(ctx, args.ContainerID, args.IfName)
	if err := errors.Join(detachErr, releaseErr); err != nil {
		return types.NewError(ErrPlumbing,
			fmt.Sprintf("owlcni could not fully remove the pod's networking; the runtime will try again. If it keeps failing, delete host interface %s with `ip link del` and the pod's file in %s by hand",
				iface.HostVethName(args.ContainerID, args.IfName), n.conf.IPAMDir()),
			err.Error())
	}
	return nil
}

// check compares three things that must agree: what ADD answered (the
// runtime sends it back as prevResult), what OwlCNI recorded, and what the
// kernel has right now.
func check(ctx context.Context, n *network, args agent.Request) error {
	fix := "delete the pod so that it is created again"

	rec, err := n.plumber.Record(args.ContainerID, args.IfName)
	if err != nil {
		return types.NewError(types.ErrIOFailure, "owlcni could not read its record of this pod: "+fix, err.Error())
	}
	if rec == nil {
		return types.NewError(types.ErrUnknownContainer,
			fmt.Sprintf("owlcni has no record of interface %s of this container in %s: %s", args.IfName, n.conf.IfaceDir(), fix), "")
	}

	var diffs []string

	leases, err := n.alloc.List(ctx)
	if err != nil {
		return types.NewError(types.ErrIOFailure, "owlcni could not read its leases in "+n.conf.IPAMDir(), err.Error())
	}
	leased := ""
	for _, l := range leases {
		if l.ContainerID == args.ContainerID && l.IfName == args.IfName {
			leased = (&net.IPNet{IP: l.IP, Mask: n.subnet.Mask}).String()
		}
	}
	if leased != rec.Address {
		diffs = append(diffs, fmt.Sprintf("the lease says %q, the record says %s", leased, rec.Address))
	}

	if err := version.ParsePrevResult(&n.conf.PluginConf); err != nil {
		return types.NewError(types.ErrDecodingFailure, "owlcni could not read prevResult in the CHECK request: this is a fault of the runtime", err.Error())
	}
	if n.conf.PrevResult == nil {
		return types.NewError(types.ErrInvalidNetworkConfig, "the CHECK request has no prevResult: the runtime must send the result of ADD", "")
	}
	prev, err := current.NewResultFromResult(n.conf.PrevResult)
	if err != nil {
		return types.NewError(types.ErrDecodingFailure, "owlcni could not convert prevResult in the CHECK request", err.Error())
	}
	inPrev := false
	for _, ip := range prev.IPs {
		if ip.Address.String() == rec.Address {
			inPrev = true
		}
	}
	if !inPrev {
		diffs = append(diffs, fmt.Sprintf("the result of ADD does not hold the recorded address %s", rec.Address))
	}

	state, err := n.plumber.Inspect(ctx, args.ContainerID, args.IfName, args.Netns)
	if err != nil {
		return types.NewError(ErrPlumbing, "owlcni could not read the pod's interfaces from the kernel: check that the plugin runs as root", err.Error())
	}
	diffs = append(diffs, iface.Verify(rec, state)...)

	if len(diffs) > 0 {
		return types.NewError(ErrCheckFailed,
			fmt.Sprintf("the pod's networking is not what owlcni built (%d difference(s), see details): %s", len(diffs), fix),
			strings.Join(diffs, "; "))
	}
	return nil
}

// gc removes what no pod uses any more. The runtime sends the list of
// attachments that are still alive ("cni.dev/valid-attachments", SPEC.md,
// Section 4, GC); every lease and every interface record that is not on it
// belongs to a pod that is gone, for example because the node lost power
// before DEL arrived.
//
// GC carries on after an error, so one stuck interface does not keep the
// others from being cleaned up, and reports all errors at the end.
func gc(ctx context.Context, n *network, args agent.Request) error {
	valid, given, cerr := validAttachments([]byte(args.Stdin))
	if cerr != nil {
		return cerr
	}
	if !given {
		// Without the list, "everything that is not on it" would be every
		// pod on the node. Only a runtime that names the survivors may
		// start the cleanup.
		return nil
	}
	type key struct{ id, ifName string }
	stale := map[key]bool{}
	leases, err := n.alloc.List(ctx)
	if err != nil {
		return types.NewError(types.ErrIOFailure, "owlcni could not read its leases in "+n.conf.IPAMDir(), err.Error())
	}
	for _, l := range leases {
		stale[key{l.ContainerID, l.IfName}] = true
	}
	records, err := n.plumber.Attachments()
	if err != nil {
		return types.NewError(types.ErrIOFailure, "owlcni could not read its attachment records in "+n.conf.IfaceDir(), err.Error())
	}
	for _, r := range records {
		stale[key{r.ContainerID, r.IfName}] = true
	}
	for _, v := range valid {
		delete(stale, key{v.ContainerID, v.IfName})
	}

	var errs []error
	for k := range stale {
		if err := n.plumber.Detach(ctx, k.id, k.ifName); err != nil {
			errs = append(errs, err)
		}
		if err := n.alloc.Release(ctx, k.id, k.ifName); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return types.NewError(ErrPlumbing,
			fmt.Sprintf("owlcni could not remove everything that pods left behind (%d error(s)); the runtime will try again. Look at `ls %s %s` and `ip link` on the node", len(errs), n.conf.IPAMDir(), n.conf.IfaceDir()),
			err.Error())
	}
	return nil
}

// validAttachments reads the attachments the runtime says are alive. given
// is false when the request does not carry the list at all.
// "cni.dev/attachments" is the name an early draft of the spec used.
func validAttachments(stdin []byte) (valid []types.GCAttachment, given bool, cerr *types.Error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(stdin, &raw); err != nil {
		return nil, false, types.NewError(types.ErrDecodingFailure, "owlcni could not read the GC request: this is a fault of the runtime", err.Error())
	}
	for _, name := range []string{"cni.dev/valid-attachments", "cni.dev/attachments"} {
		list, ok := raw[name]
		if !ok {
			continue
		}
		if err := json.Unmarshal(list, &valid); err != nil {
			return nil, false, types.NewError(types.ErrDecodingFailure,
				fmt.Sprintf("owlcni could not read %q in the GC request: it must be a list of {containerID, ifname}", name), err.Error())
		}
		return valid, true, nil
	}
	return nil, false, nil
}

// asError turns a nil *types.Error into a nil error. Returning the typed nil
// directly would give skel a non-nil interface value.
func asError(e *types.Error) error {
	if e == nil {
		return nil
	}
	return e
}

// Pod is what a Kubernetes runtime tells the plugin about the pod, in
// CNI_ARGS: K8S_POD_NAMESPACE=...;K8S_POD_NAME=...;K8S_POD_UID=...
type Pod struct {
	Namespace, Name, UID string
}

// PodFromArgs reads the pod from CNI_ARGS. Other runtimes do not send these
// keys; the fields are then empty.
func PodFromArgs(cniArgs string) Pod {
	var p Pod
	for _, kv := range strings.Split(cniArgs, ";") {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "K8S_POD_NAMESPACE":
			p.Namespace = v
		case "K8S_POD_NAME":
			p.Name = v
		case "K8S_POD_UID":
			p.UID = v
		}
	}
	return p
}

// podName returns "namespace/name" of the pod in CNI_ARGS, or "" when the
// runtime did not name one.
func podName(cniArgs string) string {
	p := PodFromArgs(cniArgs)
	if p.Name == "" {
		return ""
	}
	return p.Namespace + "/" + p.Name
}
