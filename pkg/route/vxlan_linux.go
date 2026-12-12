package route

import (
	"context"
	"errors"
	"fmt"
	"net"
	"syscall"

	"github.com/vishvananda/netlink"

	"github.com/kKEo/owlcni/pkg/observe"
)

// NewVXLAN returns the VXLAN routing module for this node.
func NewVXLAN(cfg VXLANConfig) *VXLAN { return &VXLAN{Config: cfg, kernel: netlinkVXLAN{}} }

// Uplink returns the interface that holds the node's address, and its MTU.
// Tunnelled packets leave through it.
func Uplink(nodeIP string) (name string, mtu int, err error) {
	link, err := uplink(nodeIP)
	if err != nil {
		return "", 0, err
	}
	return link.Attrs().Name, link.Attrs().MTU, nil
}

func uplink(nodeIP string) (netlink.Link, error) {
	ip := net.ParseIP(nodeIP)
	addrs, err := netlink.AddrList(nil, netlink.FAMILY_V4)
	if err != nil {
		return nil, fmt.Errorf("list the node's addresses: %w", err)
	}
	for _, a := range addrs {
		if a.IP.Equal(ip) {
			return netlink.LinkByIndex(a.LinkIndex)
		}
	}
	return nil, fmt.Errorf("no interface of this node has the address %s that Kubernetes lists for it (see `ip -br addr` on the node and `kubectl get nodes -o wide`)", nodeIP)
}

// RemoveVXLANDevice deletes the tunnel interface, and with it every entry
// that hangs on it. The static module calls it so that a node switched back
// from VXLAN keeps nothing of the tunnel. It is a step only when the
// interface exists.
func RemoveVXLANDevice(ctx context.Context, rec *observe.Recorder) error {
	k := netlinkVXLAN{}
	before := k.device()
	if !before.Exists {
		return nil
	}
	return rec.StepPlanned(ctx, "vxlan.device.remove", VXLANDevice, before, &VXLANDeviceState{Name: VXLANDevice}, func(context.Context) (any, error) {
		link, err := netlink.LinkByName(VXLANDevice)
		if err == nil {
			err = netlink.LinkDel(link)
		}
		return k.device(), err
	})
}

type netlinkVXLAN struct{}

func (netlinkVXLAN) device() *VXLANDeviceState {
	st := &VXLANDeviceState{Name: VXLANDevice}
	link, err := netlink.LinkByName(VXLANDevice)
	if err != nil {
		return st
	}
	st.Exists = true
	st.Up = link.Attrs().Flags&net.FlagUp != 0
	st.MAC = link.Attrs().HardwareAddr.String()
	st.MTU = link.Attrs().MTU
	if vx, ok := link.(*netlink.Vxlan); ok {
		st.VNI, st.Port = vx.VxlanId, vx.Port
		if vx.SrcAddr != nil {
			st.Local = vx.SrcAddr.String()
		}
	}
	if addrs, err := netlink.AddrList(link, netlink.FAMILY_V4); err == nil && len(addrs) > 0 {
		st.Address = addrs[0].IPNet.String()
	}
	return st
}

func (netlinkVXLAN) want(cfg VXLANConfig) (*VXLANDeviceState, error) {
	vtep, err := VTEPAddress(cfg.PodCIDR)
	if err != nil {
		return nil, err
	}
	up, err := uplink(cfg.NodeIP)
	if err != nil {
		return nil, err
	}
	return &VXLANDeviceState{
		Name: VXLANDevice, Exists: true, Up: true, VNI: VNI, Port: VXLANPort, Local: cfg.NodeIP,
		Address: vtep.String() + "/32", MAC: VTEPMAC(vtep).String(), MTU: up.Attrs().MTU - VXLANOverhead,
	}, nil
}

// ensure creates the tunnel interface, or replaces one that differs:
//
//	ip link add owlvx0 type vxlan id 4242 dstport 4789 local <node IP> dev <uplink> nolearning
//	ip link set owlvx0 address 0a:59:... mtu <uplink MTU - 50> up
//	ip addr replace <first address of the pod range>/32 dev owlvx0
//
// "nolearning": the interface must not guess which node has which MAC from
// the traffic it sees. OwlCNI tells it, with one FDB entry per node.
func (k netlinkVXLAN) ensure(cfg VXLANConfig) error {
	vtep, err := VTEPAddress(cfg.PodCIDR)
	if err != nil {
		return err
	}
	up, err := uplink(cfg.NodeIP)
	if err != nil {
		return err
	}
	if old, err := netlink.LinkByName(VXLANDevice); err == nil {
		// VNI, port and local address cannot be changed on a live interface.
		if err := netlink.LinkDel(old); err != nil {
			return fmt.Errorf("remove the old %s: %w", VXLANDevice, err)
		}
	}
	attrs := netlink.NewLinkAttrs()
	attrs.Name = VXLANDevice
	attrs.MTU = up.Attrs().MTU - VXLANOverhead
	attrs.HardwareAddr = VTEPMAC(vtep)
	vx := &netlink.Vxlan{
		LinkAttrs:    attrs,
		VxlanId:      VNI,
		VtepDevIndex: up.Attrs().Index,
		SrcAddr:      net.ParseIP(cfg.NodeIP),
		Port:         VXLANPort,
		Learning:     false,
	}
	if err := netlink.LinkAdd(vx); err != nil {
		return fmt.Errorf("create %s (does the node's kernel have the vxlan module, and is UDP port %d free?): %w", VXLANDevice, VXLANPort, err)
	}
	link, err := netlink.LinkByName(VXLANDevice)
	if err != nil {
		return err
	}
	if err := netlink.AddrReplace(link, &netlink.Addr{IPNet: &net.IPNet{IP: vtep, Mask: net.CIDRMask(32, 32)}}); err != nil {
		return fmt.Errorf("give %s the address %s: %w", VXLANDevice, vtep, err)
	}
	if err := netlink.LinkSetUp(link); err != nil {
		return fmt.Errorf("set %s up: %w", VXLANDevice, err)
	}
	return nil
}

func (netlinkVXLAN) peers() ([]NodeRoute, error) {
	routes, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{Protocol: Protocol}, netlink.RT_FILTER_PROTOCOL)
	if err != nil {
		return nil, err
	}
	// The two other tables, by what they are looked up with.
	macOf, nodeOf := map[string]string{}, map[string]string{}
	index := -1
	if link, err := netlink.LinkByName(VXLANDevice); err == nil {
		index = link.Attrs().Index
		if arp, err := netlink.NeighList(index, netlink.FAMILY_V4); err == nil {
			for _, n := range arp {
				macOf[n.IP.String()] = n.HardwareAddr.String()
			}
		}
		if fdb, err := netlink.NeighList(index, syscall.AF_BRIDGE); err == nil {
			for _, n := range fdb {
				if n.IP != nil {
					nodeOf[n.HardwareAddr.String()] = n.IP.String()
				}
			}
		}
	}
	var out []NodeRoute
	for _, r := range routes {
		if r.Dst == nil {
			continue
		}
		p := NodeRoute{PodCIDR: r.Dst.String()}
		// Complete means: the route goes through the tunnel to the peer's
		// tunnel end, and both other entries exist for it. Anything else,
		// such as a route the static module left, counts as "to change".
		if vtep, err := VTEPAddress(p.PodCIDR); err == nil && r.LinkIndex == index && r.Gw.Equal(vtep) {
			mac := VTEPMAC(vtep).String()
			if macOf[vtep.String()] == mac {
				p.Via = nodeOf[mac]
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// set writes the three entries of a peer. Each call replaces what is there,
// so it serves for a new peer and for one whose node address changed.
//
//	bridge fdb replace <vtep MAC> dev owlvx0 dst <node IP>
//	ip neigh replace <vtep IP> lladdr <vtep MAC> dev owlvx0 nud permanent
//	ip route replace <pod range> via <vtep IP> dev owlvx0 onlink proto 158
func (netlinkVXLAN) set(p VXLANPeer) error {
	link, err := netlink.LinkByName(VXLANDevice)
	if err != nil {
		return fmt.Errorf("look up %s: %w", VXLANDevice, err)
	}
	mac, err := net.ParseMAC(p.MAC)
	if err != nil {
		return err
	}
	vtep := net.ParseIP(p.VTEP)
	_, dst, err := net.ParseCIDR(p.PodCIDR)
	if err != nil {
		return err
	}
	index := link.Attrs().Index
	err = netlink.NeighSet(&netlink.Neigh{
		LinkIndex: index, Family: syscall.AF_BRIDGE, Flags: netlink.NTF_SELF, State: netlink.NUD_PERMANENT,
		IP: net.ParseIP(p.NodeIP), HardwareAddr: mac,
	})
	if err != nil {
		return fmt.Errorf("bridge fdb replace %s: %w", p.FDB, err)
	}
	err = netlink.NeighSet(&netlink.Neigh{LinkIndex: index, State: netlink.NUD_PERMANENT, IP: vtep, HardwareAddr: mac})
	if err != nil {
		return fmt.Errorf("ip neigh replace %s: %w", p.Neigh, err)
	}
	// "onlink": the gateway is not in any range this node has an address
	// in. The flag tells the kernel to take our word that it is reachable
	// through this interface.
	err = netlink.RouteReplace(&netlink.Route{
		Dst: dst, Gw: vtep, LinkIndex: index, Flags: int(netlink.FLAG_ONLINK), Protocol: Protocol,
	})
	if err != nil {
		return fmt.Errorf("ip route replace %s: %w", p.Route, err)
	}
	return nil
}

func (netlinkVXLAN) remove(podCIDR string) error {
	_, dst, err := net.ParseCIDR(podCIDR)
	if err != nil {
		return err
	}
	var errs []error
	if err := netlink.RouteDel(&netlink.Route{Dst: dst, Protocol: Protocol}); err != nil && !errors.Is(err, syscall.ESRCH) {
		errs = append(errs, fmt.Errorf("ip route del %s: %w", podCIDR, err))
	}
	link, err := netlink.LinkByName(VXLANDevice)
	vtep, verr := VTEPAddress(podCIDR)
	if err != nil || verr != nil {
		return errors.Join(errs...)
	}
	mac := VTEPMAC(vtep)
	index := link.Attrs().Index
	// The entries may be gone already; what matters is that they are gone.
	_ = netlink.NeighDel(&netlink.Neigh{LinkIndex: index, IP: vtep, HardwareAddr: mac})
	if fdb, err := netlink.NeighList(index, syscall.AF_BRIDGE); err == nil {
		for i := range fdb {
			if fdb[i].HardwareAddr.String() == mac.String() {
				_ = netlink.NeighDel(&fdb[i])
			}
		}
	}
	return errors.Join(errs...)
}
