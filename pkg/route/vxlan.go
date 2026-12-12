package route

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"

	"github.com/kKEo/owlcni/pkg/observe"
)

const (
	// VXLANDevice is the name of the tunnel interface on every node.
	VXLANDevice = "owlvx0"
	// VNI is the VXLAN network identifier: the number in every tunnelled
	// packet that says which virtual network it belongs to. All OwlCNI
	// nodes of a cluster use the same one.
	VNI = 4242
	// VXLANPort is the UDP port the tunnelled packets go to (the port IANA
	// assigned to VXLAN).
	VXLANPort = 4789
	// VXLANOverhead is what the tunnel adds to every packet: an outer IPv4
	// header (20 bytes), UDP (8), the VXLAN header (8) and the inner
	// Ethernet header (14). The pods' MTU must be that much smaller than
	// the nodes', or full-size packets would not fit.
	VXLANOverhead = 50
)

// VTEPAddress returns the address of a node's tunnel end ("VTEP", VXLAN
// tunnel end point): the first address of its pod range, which no pod gets
// (10.244.1.0 for 10.244.1.0/24). Every node can work it out for every
// other node, so nothing has to be published.
func VTEPAddress(podCIDR string) (net.IP, error) {
	_, n, err := net.ParseCIDR(podCIDR)
	if err != nil || n.IP.To4() == nil {
		return nil, fmt.Errorf("pod range %q is not an IPv4 CIDR", podCIDR)
	}
	return n.IP.To4(), nil
}

// VTEPMAC returns the MAC of the tunnel end with the given address: 0a:59
// followed by the four bytes of the address. Like the address it is derived,
// not negotiated. (The node bridge uses 0a:58 the same way.)
func VTEPMAC(vtep net.IP) net.HardwareAddr {
	ip := vtep.To4()
	return net.HardwareAddr{0x0a, 0x59, ip[0], ip[1], ip[2], ip[3]}
}

// VXLANPeer is everything this node holds about one other node. A packet for
// a pod over there takes three lookups, and each has its own table entry:
//
//	Route  which gateway? "10.244.2.0/24 via 10.244.2.0 dev owlvx0 onlink"
//	Neigh  which MAC has that gateway? "10.244.2.0 lladdr 0a:59:0a:f4:02:00"
//	FDB    which node has that MAC? "0a:59:0a:f4:02:00 dst 10.89.0.3"
//
// The last answer is the outer destination: the packet is wrapped in UDP and
// sent to that node.
type VXLANPeer struct {
	Node    string `json:"node,omitempty"`
	PodCIDR string `json:"pod_cidr"`
	NodeIP  string `json:"node_ip"`
	VTEP    string `json:"vtep"`
	MAC     string `json:"vtep_mac"`
	Route   string `json:"route"`
	Neigh   string `json:"neigh"`
	FDB     string `json:"fdb"`
}

// peerOf works out the three entries for a node.
func peerOf(r NodeRoute) (VXLANPeer, error) {
	vtep, err := VTEPAddress(r.PodCIDR)
	if err != nil {
		return VXLANPeer{}, fmt.Errorf("node %s: %w", r.Node, err)
	}
	if net.ParseIP(r.Via).To4() == nil {
		return VXLANPeer{}, fmt.Errorf("address %q of node %s is not an IPv4 address", r.Via, r.Node)
	}
	mac := VTEPMAC(vtep).String()
	return VXLANPeer{
		Node: r.Node, PodCIDR: r.PodCIDR, NodeIP: r.Via, VTEP: vtep.String(), MAC: mac,
		Route: fmt.Sprintf("%s via %s dev %s onlink", r.PodCIDR, vtep, VXLANDevice),
		Neigh: fmt.Sprintf("%s lladdr %s dev %s", vtep, mac, VXLANDevice),
		FDB:   fmt.Sprintf("%s dev %s dst %s", mac, VXLANDevice, r.Via),
	}, nil
}

// VXLANDeviceState is how the tunnel interface looks.
type VXLANDeviceState struct {
	Name    string `json:"name"`
	Exists  bool   `json:"exists"`
	Up      bool   `json:"up,omitempty"`
	VNI     int    `json:"vni,omitempty"`
	Port    int    `json:"port,omitempty"`
	Local   string `json:"local,omitempty"` // the node address tunnelled packets leave from
	Address string `json:"address,omitempty"`
	MAC     string `json:"mac,omitempty"`
	MTU     int    `json:"mtu,omitempty"`
}

// VXLANConfig is what a node needs to know about itself.
type VXLANConfig struct {
	// NodeIP is this node's address; tunnelled packets leave from it.
	NodeIP string
	// PodCIDR is this node's pod range; its tunnel end is derived from it.
	PodCIDR string
}

// vxlanKernel is the part of the kernel VXLAN needs; tests use a fake.
type vxlanKernel interface {
	device() *VXLANDeviceState
	// want returns the device as ensure would leave it.
	want(cfg VXLANConfig) (*VXLANDeviceState, error)
	ensure(cfg VXLANConfig) error
	// peers returns one NodeRoute per pod range that has a route of ours.
	// Via is the node address from the FDB when all three entries are as
	// peerOf wants them, and empty otherwise.
	peers() ([]NodeRoute, error)
	set(VXLANPeer) error
	remove(podCIDR string) error
}

// VXLAN connects the nodes with a tunnel: a pod's packet for another node
// is wrapped in a UDP packet from node to node and unwrapped there. Unlike
// Static it does not need the nodes on one L2 segment: any network that
// carries UDP between them will do. The price is 50 bytes per packet and
// three table entries per node instead of one.
type VXLAN struct {
	Recorder *observe.Recorder
	Config   VXLANConfig
	kernel   vxlanKernel
}

var _ Router = (*VXLAN)(nil)

// List returns the peers whose three entries are complete, by pod range.
func (v *VXLAN) List(_ context.Context) ([]NodeRoute, error) {
	if v.kernel == nil {
		return nil, ErrUnsupported
	}
	all, err := v.kernel.peers()
	if err != nil {
		return nil, err
	}
	var out []NodeRoute
	for _, p := range all {
		if p.Via != "" {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PodCIDR < out[j].PodCIDR })
	return out, nil
}

// Sync makes sure the tunnel interface exists and gives every other node its
// three entries. Like Static.Sync it applies only the difference, records
// each change as a step of one "ROUTES" trace, and carries on after an
// error.
func (v *VXLAN) Sync(ctx context.Context, desired []NodeRoute) error {
	if v.kernel == nil {
		return ErrUnsupported
	}
	wantDev, err := v.kernel.want(v.Config)
	if err != nil {
		return err
	}
	haveDev := v.kernel.device()
	have, err := v.kernel.peers()
	if err != nil {
		return fmt.Errorf("read the node's tunnel entries: %w", err)
	}
	add, change, remove, current := diff(have, desired)
	deviceOK := *haveDev == *wantDev
	if deviceOK && len(add)+len(change)+len(remove) == 0 {
		return nil
	}

	ctx, end := v.Recorder.StartTask(ctx, "ROUTES")
	var errs []error
	if !deviceOK {
		err := v.Recorder.StepPlanned(ctx, "vxlan.device.ensure", VXLANDevice, haveDev, wantDev, func(context.Context) (any, error) {
			err := v.kernel.ensure(v.Config)
			return v.kernel.device(), err
		})
		if err != nil {
			// Without the interface no entry can be made.
			end(err)
			return err
		}
	}
	set := func(step string, r NodeRoute) {
		p, err := peerOf(r)
		var before any
		if c, ok := current[r.PodCIDR]; ok {
			before = c
		}
		if err != nil {
			errs = append(errs, v.Recorder.Step(ctx, step, r.PodCIDR, before, func(context.Context) (any, error) { return nil, err }))
			return
		}
		errs = append(errs, v.Recorder.StepPlanned(ctx, step, r.PodCIDR, before, p, func(context.Context) (any, error) {
			return p, v.kernel.set(p)
		}))
	}
	for _, r := range add {
		set("vxlan.peer.add", r)
	}
	for _, r := range change {
		set("vxlan.peer.change", r)
	}
	for _, r := range remove {
		errs = append(errs, v.Recorder.Step(ctx, "vxlan.peer.remove", r.PodCIDR, r, func(context.Context) (any, error) {
			return nil, v.kernel.remove(r.PodCIDR)
		}))
	}
	err = errors.Join(errs...)
	end(err)
	return err
}
