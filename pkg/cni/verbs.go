package cni

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/cni/pkg/types"
	current "github.com/containernetworking/cni/pkg/types/100"
	"github.com/containernetworking/cni/pkg/version"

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
}

// newPlumber is replaced in tests.
var newPlumber = func(dir string, rec *observe.Recorder) Plumber {
	p := iface.New(dir)
	p.Recorder = rec
	return p
}

// newRecorder is replaced in tests that want to look at the spans.
var newRecorder = observe.New

// lastTraceID is the trace of the call this process handled. Run writes it
// to the call log, so a line there leads to the trace and to the events.
var lastTraceID string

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

// observed opens the network like open and starts the trace of this call.
// Every step ADD, DEL and CHECK take from here on becomes a span of that
// trace and a line in the event log. The caller must call done with the
// call's outcome: it closes the trace and sends it.
//
// STATUS does not use it: the runtime polls STATUS every few seconds and it
// changes nothing, so tracing it would only bury the interesting calls.
func observed(verb string, args *skel.CmdArgs) (ctx context.Context, n *network, done func(error) error, cerr *types.Error) {
	ctx = context.Background()
	n, cerr = open(args.StdinData)
	if cerr != nil {
		return ctx, nil, nil, cerr
	}
	node, _ := os.Hostname()
	rec, err := newRecorder(ctx, observe.Config{
		OTLPEndpoint: n.conf.OTLPEndpoint,
		Node:         node,
		Sink:         observe.FileSink{Path: n.conf.EventLog()},
		FailStep:     n.conf.FailStep,
	})
	if err != nil {
		// Observability must not stop a pod from getting its network: say
		// what is wrong and carry on without a recorder.
		fmt.Fprintf(os.Stderr, "owlcni: tracing is off for this call; check \"otlpEndpoint\" in the owlcni config (it must look like http://host:4318). (%v)\n", err)
		rec = nil
	}
	n.alloc.Recorder = rec
	n.plumber = newPlumber(n.conf.IfaceDir(), rec)

	ctx, end := rec.StartCall(ctx, observe.Call{
		Verb:        verb,
		Pod:         podName(args.Args),
		ContainerID: args.ContainerID,
		Netns:       args.Netns,
		IfName:      args.IfName,
	})
	lastTraceID = observe.TraceID(ctx)
	done = func(err error) error {
		end(err)
		rec.Shutdown(context.Background())
		return err
	}
	return ctx, n, done, nil
}

// cmdAdd gives the pod an address and connects it to the node bridge.
//
// The order matters for cleaning up: the address is taken first, and when the
// plumbing then fails, both are undone before the error is returned. The
// runtime sends DEL after a failed ADD anyway, but a plugin should not count
// on somebody else to tidy up.
func cmdAdd(args *skel.CmdArgs) error {
	ctx, n, done, cerr := observed("ADD", args)
	if cerr != nil {
		return cerr
	}
	return done(add(ctx, n, args))
}

func add(ctx context.Context, n *network, args *skel.CmdArgs) error {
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
	return types.PrintResult(result, n.conf.CNIVersion)
}

// cmdDel removes the pod's interface and frees its address. The spec wants
// DEL to succeed when there is nothing left to remove: the runtime repeats
// it, sends it after a failed ADD, and may have deleted the namespace first.
// Both steps always run, so one failure does not leak the other resource.
func cmdDel(args *skel.CmdArgs) error {
	ctx, n, done, cerr := observed("DEL", args)
	if cerr != nil {
		return cerr
	}
	return done(del(ctx, n, args))
}

func del(ctx context.Context, n *network, args *skel.CmdArgs) error {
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

// cmdCheck compares three things that must agree: what ADD answered (the
// runtime sends it back as prevResult), what OwlCNI recorded, and what the
// kernel has right now.
func cmdCheck(args *skel.CmdArgs) error {
	ctx, n, done, cerr := observed("CHECK", args)
	if cerr != nil {
		return cerr
	}
	return done(check(ctx, n, args))
}

func check(ctx context.Context, n *network, args *skel.CmdArgs) error {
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

// cmdGC does nothing yet. Removing what no pod uses any more arrives with the
// agent in Milestone 4.
func cmdGC(args *skel.CmdArgs) error {
	_, cerr := ParseConfig(args.StdinData)
	return asError(cerr)
}

// cmdStatus tells the runtime whether ADD can work. The kubelet turns a
// failure into "NetworkPluginNotReady" on the node, with the message below.
func cmdStatus(args *skel.CmdArgs) error {
	_, cerr := open(args.StdinData)
	return asError(cerr)
}

// asError turns a nil *types.Error into a nil error. Returning the typed nil
// directly would give skel a non-nil interface value.
func asError(e *types.Error) error {
	if e == nil {
		return nil
	}
	return e
}

// podName reads "namespace/name" from CNI_ARGS, where Kubernetes runtimes put
// it as K8S_POD_NAMESPACE=...;K8S_POD_NAME=... It returns "" for other runtimes.
func podName(cniArgs string) string {
	var ns, name string
	for _, kv := range strings.Split(cniArgs, ";") {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "K8S_POD_NAMESPACE":
			ns = v
		case "K8S_POD_NAME":
			name = v
		}
	}
	if name == "" {
		return ""
	}
	return ns + "/" + name
}
