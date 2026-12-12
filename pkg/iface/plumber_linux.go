package iface

import (
	"context"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"

	"github.com/containernetworking/plugins/pkg/ns"
	"github.com/vishvananda/netlink"

	"github.com/kKEo/owlcni/pkg/observe"
)

// Plumber builds and removes pod attachments with netlink, the kernel
// interface that the `ip` command uses too. Each method below can be read
// next to the `ip` commands in its comments: they do the same thing.
//
// Every change goes through Recorder.Step. The step names are:
//
//	iface.bridge.ensure   create the bridge if needed, give it the gateway address, set it up
//	iface.veth.create     create the veth pair, one end inside the pod
//	iface.veth.plug       plug the host end into the bridge and set it up
//	iface.pod.address     give the pod's interface its address
//	iface.pod.up          set the pod's interface up
//	iface.pod.route       add the pod's default route
//	iface.pod.announce    tell the neighbours which MAC has the pod's address now (gratuitous ARP)
//	iface.record.save     write the attachment record
//	iface.veth.delete     delete the host end, and with it the pod's end
//	iface.record.delete   remove the attachment record
type Plumber struct {
	Records Records
	// Recorder gets one step per change. Nil records nothing.
	Recorder *observe.Recorder
}

// New returns a Plumber that keeps its attachment records in dir.
func New(dir string) *Plumber { return &Plumber{Records: Records{Dir: dir}} }

// EnsureBridge makes sure the node bridge exists, holds the gateway address
// and is up. It is safe to call for every pod and from parallel ADD calls.
//
//	ip link add owl0 type bridge
//	ip addr replace 10.244.1.1/24 dev owl0
//	ip link set owl0 up
func (p *Plumber) EnsureBridge(ctx context.Context, name string, gateway *net.IPNet, mtu int) (Link, error) {
	// What the bridge will be, for a dry run: the same bridge when it
	// exists, a new one with the derived MAC otherwise.
	now := describe(name)
	planned := &LinkState{Name: name, Exists: true, Up: true, MAC: now.MAC, MTU: now.MTU, Addresses: []string{gateway.String()}}
	if !now.Exists {
		planned.MAC, planned.MTU = BridgeMAC(gateway.IP).String(), mtu
	}
	out := Link{Name: name, MAC: planned.MAC}
	err := p.Recorder.StepPlanned(ctx, "iface.bridge.ensure", name, now, planned, func(context.Context) (any, error) {
		link, err := netlink.LinkByName(name)
		if isNotFound(err) {
			attrs := netlink.NewLinkAttrs()
			attrs.Name = name
			attrs.MTU = mtu
			// Left alone, a bridge takes over the lowest MAC of its ports, so
			// its MAC would change as pods come and go and every pod would have
			// to learn its gateway's MAC again. A MAC given at creation stays.
			// It is derived from the gateway address (0a:58 plus the four bytes
			// of the address), so it is also the same after a node restart.
			attrs.HardwareAddr = BridgeMAC(gateway.IP)
			// Another ADD may create the bridge between the lookup and here;
			// "already exists" is then the result we wanted.
			if err := netlink.LinkAdd(&netlink.Bridge{LinkAttrs: attrs}); err != nil && !errors.Is(err, syscall.EEXIST) {
				return describe(name), fmt.Errorf("create bridge %s (is the plugin running as root?): %w", name, err)
			}
			link, err = netlink.LinkByName(name)
		}
		if err != nil {
			return describe(name), fmt.Errorf("look up bridge %s: %w", name, err)
		}
		if link.Type() != "bridge" {
			return describe(name), fmt.Errorf("interface %s exists but is a %s, not a bridge: remove it or set another \"bridge\" name in the OwlCNI config", name, link.Type())
		}
		if err := netlink.AddrReplace(link, &netlink.Addr{IPNet: gateway}); err != nil {
			return describe(name), fmt.Errorf("give bridge %s the gateway address %s: %w", name, gateway, err)
		}
		if err := netlink.LinkSetUp(link); err != nil {
			return describe(name), fmt.Errorf("set bridge %s up: %w", name, err)
		}
		out = Link{Name: name, MAC: link.Attrs().HardwareAddr.String()}
		return describe(name), nil
	})
	return out, err
}

// Attach connects a pod's network namespace to the node bridge.
//
//	ip link add owl1a2b3c4d5e6 type veth peer name eth0 netns <pod>
//	ip link set owl1a2b3c4d5e6 master owl0 up
//	ip -n <pod> addr add 10.244.1.2/24 dev eth0
//	ip -n <pod> link set eth0 up
//	ip -n <pod> route add default via 10.244.1.1
//
// When a step fails, Attach removes what the earlier steps created.
func (p *Plumber) Attach(ctx context.Context, req Request) (*Attachment, error) {
	mtu := req.MTU
	if mtu == 0 {
		mtu = DefaultMTU
	}
	gateway := &net.IPNet{IP: req.Gateway, Mask: req.Address.Mask}
	bridge, err := p.EnsureBridge(ctx, req.Bridge, gateway, mtu)
	if err != nil {
		return nil, err
	}

	// A dry run may come without a pod: "what would happen for a new pod on
	// this node". Then there is no namespace to look into.
	explain := observe.Explaining(ctx)
	var podNS ns.NetNS
	if !explain || req.Netns != "" {
		podNS, err = ns.GetNS(req.Netns)
		if err != nil {
			return nil, fmt.Errorf("open the pod's network namespace %s: %w", req.Netns, err)
		}
		defer func() { _ = podNS.Close() }()
	}
	pod := func() *LinkState {
		if podNS == nil {
			return &LinkState{Name: req.IfName}
		}
		return describeIn(podNS, req.IfName)
	}

	// The spec: ADD must fail when the interface name is taken in the pod.
	// This only reads, so it is not a step.
	if pod().Exists {
		return nil, fmt.Errorf("%w: %s in %s", ErrExists, req.IfName, req.Netns)
	}

	hostName := HostVethName(req.ContainerID, req.IfName)
	type pair struct {
		Host *LinkState `json:"host"`
		Pod  *LinkState `json:"pod"`
	}
	both := func() pair { return pair{Host: describe(hostName), Pod: pod()} }

	// A veth pair is a virtual cable: one end stays on the node, the other
	// is created directly inside the pod's namespace under its final name.
	// The states a dry run shows as "after". They build on each other, the
	// way the real steps do.
	planHost := &LinkState{Name: hostName, Exists: true, MTU: mtu}
	planPod := &LinkState{Name: req.IfName, Exists: true, MTU: mtu}
	// A copy: planPod goes on changing with the later steps.
	created := *planPod
	err = p.Recorder.StepPlanned(ctx, "iface.veth.create", hostName, both(), pair{Host: planHost, Pod: &created}, func(context.Context) (any, error) {
		// A leftover host end from an attachment that was never cleaned up
		// would make the creation fail with "file exists". It has no pod any
		// more (the name check above passed), so remove it.
		if old, err := netlink.LinkByName(hostName); err == nil {
			_ = netlink.LinkDel(old)
		}
		attrs := netlink.NewLinkAttrs()
		attrs.Name = hostName
		attrs.MTU = mtu
		veth := &netlink.Veth{
			LinkAttrs:     attrs,
			PeerName:      req.IfName,
			PeerNamespace: netlink.NsFd(int(podNS.Fd())),
		}
		if err := netlink.LinkAdd(veth); err != nil {
			return both(), fmt.Errorf("create veth pair %s <-> %s: %w", hostName, req.IfName, err)
		}
		return both(), nil
	})
	if err != nil {
		return nil, err
	}
	// From here on, deleting the host end undoes everything: the kernel
	// removes the other end of a veth pair together with it.
	fail := func(err error) (*Attachment, error) {
		_ = p.deleteVeth(ctx, hostName)
		return nil, err
	}

	var hostMAC string
	planHost = &LinkState{Name: hostName, Exists: true, Up: true, MTU: mtu, Master: req.Bridge}
	err = p.Recorder.StepPlanned(ctx, "iface.veth.plug", hostName, describe(hostName), planHost, func(context.Context) (any, error) {
		host, err := netlink.LinkByName(hostName)
		if err != nil {
			return describe(hostName), fmt.Errorf("look up the new host interface %s: %w", hostName, err)
		}
		hostMAC = host.Attrs().HardwareAddr.String()
		br, err := netlink.LinkByName(req.Bridge)
		if err != nil {
			return describe(hostName), fmt.Errorf("look up bridge %s: %w", req.Bridge, err)
		}
		if err := netlink.LinkSetMaster(host, br); err != nil {
			return describe(hostName), fmt.Errorf("plug %s into bridge %s: %w", hostName, req.Bridge, err)
		}
		if err := netlink.LinkSetUp(host); err != nil {
			return describe(hostName), fmt.Errorf("set %s up: %w", hostName, err)
		}
		return describe(hostName), nil
	})
	if err != nil {
		return fail(err)
	}

	// inPod runs one netlink change on the pod's interface, inside the pod's
	// namespace, as a step.
	inPod := func(step string, planned LinkState, change func(link netlink.Link) error) error {
		return p.Recorder.StepPlanned(ctx, step, req.IfName, pod(), &planned, func(context.Context) (any, error) {
			err := podNS.Do(func(ns.NetNS) error {
				link, err := netlink.LinkByName(req.IfName)
				if err != nil {
					return fmt.Errorf("look up %s in the pod: %w", req.IfName, err)
				}
				return change(link)
			})
			return pod(), err
		})
	}
	planPod.Addresses = []string{req.Address.String()}
	err = inPod("iface.pod.address", *planPod, func(link netlink.Link) error {
		if err := netlink.AddrAdd(link, &netlink.Addr{IPNet: req.Address}); err != nil {
			return fmt.Errorf("give %s the address %s: %w", req.IfName, req.Address, err)
		}
		return nil
	})
	if err != nil {
		return fail(err)
	}
	planPod.Up = true
	err = inPod("iface.pod.up", *planPod, func(link netlink.Link) error {
		if err := netlink.LinkSetUp(link); err != nil {
			return fmt.Errorf("set %s up in the pod: %w", req.IfName, err)
		}
		return nil
	})
	if err != nil {
		return fail(err)
	}
	// The default route can only be added once the interface is up and has
	// an address that makes the gateway reachable.
	planPod.Routes = []string{"default via " + req.Gateway.String()}
	err = inPod("iface.pod.route", *planPod, func(link netlink.Link) error {
		route := &netlink.Route{
			LinkIndex: link.Attrs().Index,
			Dst:       &net.IPNet{IP: net.IPv4zero, Mask: net.CIDRMask(0, 32)},
			Gw:        req.Gateway,
		}
		if err := netlink.RouteAdd(route); err != nil {
			return fmt.Errorf("add the pod's default route via %s: %w", req.Gateway, err)
		}
		return nil
	})
	if err != nil {
		return fail(err)
	}

	// Addresses are reused: the next pod gets the address of one that left,
	// with another MAC. The node and the pod's neighbours remember the old
	// MAC for up to a minute and would send into the void until then. A
	// gratuitous ARP, a broadcast that says "this address is at this MAC",
	// makes them update at once.
	//
	// The kernel can send it by itself when an interface comes up
	// (arp_notify), but that moment is too early here: the bridge starts
	// forwarding on the port only after it has noticed that the link is up,
	// and drops the announcement. So wait for the port, then send.
	planAnnounce := map[string]string{"address": req.Address.IP.String()}
	err = p.Recorder.StepPlanned(ctx, "iface.pod.announce", req.IfName, nil, planAnnounce, func(context.Context) (any, error) {
		waitForCarrier(hostName, time.Second)
		err := podNS.Do(func(ns.NetNS) error {
			link, err := netlink.LinkByName(req.IfName)
			if err != nil {
				return fmt.Errorf("look up %s in the pod: %w", req.IfName, err)
			}
			return announce(link, req.Address.IP)
		})
		if err != nil {
			return nil, fmt.Errorf("announce %s on %s: %w", req.Address.IP, req.IfName, err)
		}
		return map[string]string{"address": req.Address.IP.String(), "mac": pod().MAC}, nil
	})
	if err != nil {
		return fail(err)
	}

	att := &Attachment{
		ContainerID: req.ContainerID,
		IfName:      req.IfName,
		Netns:       req.Netns,
		Bridge:      bridge,
		Host:        Link{Name: hostName, MAC: hostMAC},
		Pod:         Link{Name: req.IfName, MAC: pod().MAC, Sandbox: req.Netns},
		Address:     req.Address.String(),
		Gateway:     req.Gateway.String(),
		MTU:         mtu,
		Time:        time.Now().UTC(),
	}
	err = p.Recorder.StepPlanned(ctx, "iface.record.save", p.Records.path(req.ContainerID, req.IfName), nil, att, func(context.Context) (any, error) {
		return att, p.Records.Save(att)
	})
	if err != nil {
		return fail(err)
	}
	return att, nil
}

// deleteVeth removes the host end of a veth pair, and with it the pod's end.
// A missing interface is not an error.
func (p *Plumber) deleteVeth(ctx context.Context, hostName string) error {
	return p.Recorder.Step(ctx, "iface.veth.delete", hostName, describe(hostName), func(context.Context) (any, error) {
		link, err := netlink.LinkByName(hostName)
		switch {
		case isNotFound(err):
			// Already gone, for example because the runtime deleted the
			// pod's namespace first: that removes both ends of the pair.
		case err != nil:
			return describe(hostName), fmt.Errorf("look up host interface %s: %w", hostName, err)
		default:
			if err := netlink.LinkDel(link); err != nil && !isNotFound(err) {
				return describe(hostName), fmt.Errorf("delete host interface %s: %w", hostName, err)
			}
		}
		return describe(hostName), nil
	})
}

// Detach removes an attachment. It succeeds when the interface, the pod's
// namespace or the record is already gone, because the runtime may send DEL
// more than once and also after an ADD that failed half-way.
//
//	ip link del owl1a2b3c4d5e6
//
// The bridge stays: other pods use it.
func (p *Plumber) Detach(ctx context.Context, containerID, ifName string) error {
	if err := p.deleteVeth(ctx, HostVethName(containerID, ifName)); err != nil {
		return err
	}
	path := p.Records.path(containerID, ifName)
	before, _ := p.Records.Load(containerID, ifName)
	return p.Recorder.Step(ctx, "iface.record.delete", path, before, func(context.Context) (any, error) {
		return nil, p.Records.Delete(containerID, ifName)
	})
}

// Inspect reads the live state of an attachment from the kernel. netns may be
// empty or point to a namespace that no longer exists.
func (p *Plumber) Inspect(_ context.Context, containerID, ifName, netns string) (*State, error) {
	st := &State{HostVeth: HostVethName(containerID, ifName)}
	host := describe(st.HostVeth)
	st.HostExists, st.HostUp, st.HostMaster = host.Exists, host.Up, host.Master

	if netns == "" {
		return st, nil
	}
	podNS, err := ns.GetNS(netns)
	if err != nil {
		var gone ns.NSPathNotExistErr
		if errors.As(err, &gone) {
			return st, nil
		}
		return nil, fmt.Errorf("open the pod's network namespace %s: %w", netns, err)
	}
	defer func() { _ = podNS.Close() }()
	st.NetnsExists = true

	pod := describeIn(podNS, ifName)
	st.PodExists, st.PodUp, st.PodMAC, st.PodAddresses = pod.Exists, pod.Up, pod.MAC, pod.Addresses
	err = podNS.Do(func(ns.NetNS) error {
		link, err := netlink.LinkByName(ifName)
		if err != nil {
			return nil
		}
		routes, err := netlink.RouteList(link, netlink.FAMILY_V4)
		if err != nil {
			return fmt.Errorf("list the routes of %s in the pod: %w", ifName, err)
		}
		for _, r := range routes {
			if r.Gw != nil && isDefault(r.Dst) {
				st.DefaultGateway = r.Gw.String()
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return st, nil
}

// Record returns the stored record of an attachment, or nil when there is none.
func (p *Plumber) Record(containerID, ifName string) (*Attachment, error) {
	return p.Records.Load(containerID, ifName)
}

// describe reads the state of an interface in the current namespace. It
// never fails: what cannot be read is left out, and a missing interface has
// Exists false.
func describe(name string) *LinkState {
	st := &LinkState{Name: name}
	link, err := netlink.LinkByName(name)
	if err != nil {
		return st
	}
	attrs := link.Attrs()
	st.Exists = true
	st.Up = attrs.Flags&net.FlagUp != 0
	st.MAC = attrs.HardwareAddr.String()
	st.MTU = attrs.MTU
	if attrs.MasterIndex != 0 {
		if master, err := netlink.LinkByIndex(attrs.MasterIndex); err == nil {
			st.Master = master.Attrs().Name
		}
	}
	if addrs, err := netlink.AddrList(link, netlink.FAMILY_V4); err == nil {
		for _, a := range addrs {
			st.Addresses = append(st.Addresses, a.IPNet.String())
		}
	}
	if routes, err := netlink.RouteList(link, netlink.FAMILY_V4); err == nil {
		for _, r := range routes {
			switch {
			case r.Gw != nil && isDefault(r.Dst):
				st.Routes = append(st.Routes, "default via "+r.Gw.String())
			case r.Dst != nil:
				st.Routes = append(st.Routes, r.Dst.String())
			}
		}
	}
	return st
}

// describeIn is describe for an interface inside a pod's namespace.
func describeIn(podNS ns.NetNS, name string) *LinkState {
	st := &LinkState{Name: name}
	_ = podNS.Do(func(ns.NetNS) error {
		st = describe(name)
		return nil
	})
	return st
}

// isDefault tells whether a route destination means "everything". A nil
// destination is how older kernels and libraries spell the default route.
func isDefault(dst *net.IPNet) bool {
	if dst == nil {
		return true
	}
	ones, _ := dst.Mask.Size()
	return ones == 0
}

func isNotFound(err error) bool {
	var nf netlink.LinkNotFoundError
	return errors.As(err, &nf)
}

// Attachments returns the record of every attachment on the node.
func (p *Plumber) Attachments() ([]*Attachment, error) { return p.Records.List() }

// waitForCarrier waits until the node's end of a veth pair reports that the
// link is up, or until the time is over. The link is up once both ends are;
// the bridge forwards on the port from that moment.
func waitForCarrier(hostName string, limit time.Duration) {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if l, err := netlink.LinkByName(hostName); err == nil && l.Attrs().OperState == netlink.OperUp {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}
