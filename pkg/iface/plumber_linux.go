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
)

// Plumber builds and removes pod attachments with netlink, the kernel
// interface that the `ip` command uses too. Each method below can be read
// next to the `ip` commands in its comments: they do the same thing.
type Plumber struct {
	Records Records
}

// New returns a Plumber that keeps its attachment records in dir.
func New(dir string) *Plumber { return &Plumber{Records: Records{Dir: dir}} }

// EnsureBridge makes sure the node bridge exists, holds the gateway address
// and is up. It is safe to call for every pod and from parallel ADD calls.
//
//	ip link add owl0 type bridge
//	ip addr replace 10.244.1.1/24 dev owl0
//	ip link set owl0 up
func (p *Plumber) EnsureBridge(_ context.Context, name string, gateway *net.IPNet, mtu int) (Link, error) {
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
			return Link{}, fmt.Errorf("create bridge %s (is the plugin running as root?): %w", name, err)
		}
		link, err = netlink.LinkByName(name)
	}
	if err != nil {
		return Link{}, fmt.Errorf("look up bridge %s: %w", name, err)
	}
	if link.Type() != "bridge" {
		return Link{}, fmt.Errorf("interface %s exists but is a %s, not a bridge: remove it or set another \"bridge\" name in the OwlCNI config", name, link.Type())
	}
	if err := netlink.AddrReplace(link, &netlink.Addr{IPNet: gateway}); err != nil {
		return Link{}, fmt.Errorf("give bridge %s the gateway address %s: %w", name, gateway, err)
	}
	if err := netlink.LinkSetUp(link); err != nil {
		return Link{}, fmt.Errorf("set bridge %s up: %w", name, err)
	}
	return Link{Name: name, MAC: link.Attrs().HardwareAddr.String()}, nil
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

	podNS, err := ns.GetNS(req.Netns)
	if err != nil {
		return nil, fmt.Errorf("open the pod's network namespace %s: %w", req.Netns, err)
	}
	defer func() { _ = podNS.Close() }()

	// The spec: ADD must fail when the interface name is taken in the pod.
	err = podNS.Do(func(ns.NetNS) error {
		if _, err := netlink.LinkByName(req.IfName); err == nil {
			return fmt.Errorf("%w: %s in %s", ErrExists, req.IfName, req.Netns)
		} else if !isNotFound(err) {
			return fmt.Errorf("look up %s in the pod: %w", req.IfName, err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	hostName := HostVethName(req.ContainerID, req.IfName)
	// A leftover host end from an attachment that was never cleaned up would
	// make the creation below fail with "file exists". It has no pod any
	// more (the name check above passed), so remove it.
	if old, err := netlink.LinkByName(hostName); err == nil {
		_ = netlink.LinkDel(old)
	}

	// A veth pair is a virtual cable: one end stays on the node, the other
	// is created directly inside the pod's namespace under its final name.
	attrs := netlink.NewLinkAttrs()
	attrs.Name = hostName
	attrs.MTU = mtu
	veth := &netlink.Veth{
		LinkAttrs:     attrs,
		PeerName:      req.IfName,
		PeerNamespace: netlink.NsFd(int(podNS.Fd())),
	}
	if err := netlink.LinkAdd(veth); err != nil {
		return nil, fmt.Errorf("create veth pair %s <-> %s: %w", hostName, req.IfName, err)
	}
	// From here on, deleting the host end undoes everything: the kernel
	// removes the other end of a veth pair together with it.
	undo := func() {
		if l, err := netlink.LinkByName(hostName); err == nil {
			_ = netlink.LinkDel(l)
		}
	}

	host, err := netlink.LinkByName(hostName)
	if err != nil {
		undo()
		return nil, fmt.Errorf("look up the new host interface %s: %w", hostName, err)
	}
	br, err := netlink.LinkByName(req.Bridge)
	if err != nil {
		undo()
		return nil, fmt.Errorf("look up bridge %s: %w", req.Bridge, err)
	}
	if err := netlink.LinkSetMaster(host, br); err != nil {
		undo()
		return nil, fmt.Errorf("plug %s into bridge %s: %w", hostName, req.Bridge, err)
	}
	if err := netlink.LinkSetUp(host); err != nil {
		undo()
		return nil, fmt.Errorf("set %s up: %w", hostName, err)
	}

	var podMAC string
	err = podNS.Do(func(ns.NetNS) error {
		pod, err := netlink.LinkByName(req.IfName)
		if err != nil {
			return fmt.Errorf("look up %s in the pod: %w", req.IfName, err)
		}
		podMAC = pod.Attrs().HardwareAddr.String()
		if err := netlink.AddrAdd(pod, &netlink.Addr{IPNet: req.Address}); err != nil {
			return fmt.Errorf("give %s the address %s: %w", req.IfName, req.Address, err)
		}
		if err := netlink.LinkSetUp(pod); err != nil {
			return fmt.Errorf("set %s up in the pod: %w", req.IfName, err)
		}
		// The default route can only be added once the interface is up and
		// has an address that makes the gateway reachable.
		route := &netlink.Route{
			LinkIndex: pod.Attrs().Index,
			Dst:       &net.IPNet{IP: net.IPv4zero, Mask: net.CIDRMask(0, 32)},
			Gw:        req.Gateway,
		}
		if err := netlink.RouteAdd(route); err != nil {
			return fmt.Errorf("add the pod's default route via %s: %w", req.Gateway, err)
		}
		return nil
	})
	if err != nil {
		undo()
		return nil, err
	}

	att := &Attachment{
		ContainerID: req.ContainerID,
		IfName:      req.IfName,
		Netns:       req.Netns,
		Bridge:      bridge,
		Host:        Link{Name: hostName, MAC: host.Attrs().HardwareAddr.String()},
		Pod:         Link{Name: req.IfName, MAC: podMAC, Sandbox: req.Netns},
		Address:     req.Address.String(),
		Gateway:     req.Gateway.String(),
		MTU:         mtu,
		Time:        time.Now().UTC(),
	}
	if err := p.Records.Save(att); err != nil {
		undo()
		return nil, err
	}
	return att, nil
}

// Detach removes an attachment. It succeeds when the interface, the pod's
// namespace or the record is already gone, because the runtime may send DEL
// more than once and also after an ADD that failed half-way.
//
//	ip link del owl1a2b3c4d5e6
//
// The bridge stays: other pods use it.
func (p *Plumber) Detach(_ context.Context, containerID, ifName string) error {
	hostName := HostVethName(containerID, ifName)
	link, err := netlink.LinkByName(hostName)
	switch {
	case isNotFound(err):
		// Already gone, for example because the runtime deleted the pod's
		// namespace first: that removes both ends of the pair.
	case err != nil:
		return fmt.Errorf("look up host interface %s: %w", hostName, err)
	default:
		if err := netlink.LinkDel(link); err != nil && !isNotFound(err) {
			return fmt.Errorf("delete host interface %s: %w", hostName, err)
		}
	}
	return p.Records.Delete(containerID, ifName)
}

// Inspect reads the live state of an attachment from the kernel. netns may be
// empty or point to a namespace that no longer exists.
func (p *Plumber) Inspect(_ context.Context, containerID, ifName, netns string) (*State, error) {
	st := &State{HostVeth: HostVethName(containerID, ifName)}

	host, err := netlink.LinkByName(st.HostVeth)
	switch {
	case isNotFound(err):
	case err != nil:
		return nil, fmt.Errorf("look up host interface %s: %w", st.HostVeth, err)
	default:
		st.HostExists = true
		st.HostUp = host.Attrs().Flags&net.FlagUp != 0
		if idx := host.Attrs().MasterIndex; idx != 0 {
			if master, err := netlink.LinkByIndex(idx); err == nil {
				st.HostMaster = master.Attrs().Name
			}
		}
	}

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

	err = podNS.Do(func(ns.NetNS) error {
		pod, err := netlink.LinkByName(ifName)
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("look up %s in the pod: %w", ifName, err)
		}
		st.PodExists = true
		st.PodUp = pod.Attrs().Flags&net.FlagUp != 0
		st.PodMAC = pod.Attrs().HardwareAddr.String()
		addrs, err := netlink.AddrList(pod, netlink.FAMILY_V4)
		if err != nil {
			return fmt.Errorf("list the addresses of %s in the pod: %w", ifName, err)
		}
		for _, a := range addrs {
			st.PodAddresses = append(st.PodAddresses, a.IPNet.String())
		}
		routes, err := netlink.RouteList(pod, netlink.FAMILY_V4)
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
