package route

import (
	"fmt"
	"net"

	"github.com/vishvananda/netlink"
)

// NewStatic returns the static routing module for this node.
func NewStatic() *Static { return &Static{kernel: netlinkKernel{}} }

// netlinkKernel talks to the kernel's main routing table.
type netlinkKernel struct{}

func (netlinkKernel) list() ([]NodeRoute, error) {
	routes, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{Protocol: Protocol}, netlink.RT_FILTER_PROTOCOL)
	if err != nil {
		return nil, err
	}
	var out []NodeRoute
	for _, r := range routes {
		if r.Dst == nil || r.Gw == nil {
			continue
		}
		out = append(out, NodeRoute{PodCIDR: r.Dst.String(), Via: r.Gw.String()})
	}
	return out, nil
}

func toNetlink(r NodeRoute) (*netlink.Route, error) {
	_, dst, err := net.ParseCIDR(r.PodCIDR)
	if err != nil {
		return nil, fmt.Errorf("pod range %q of node %s: %w", r.PodCIDR, r.Node, err)
	}
	gw := net.ParseIP(r.Via)
	if gw == nil {
		return nil, fmt.Errorf("address %q of node %s is not an IP address", r.Via, r.Node)
	}
	return &netlink.Route{Dst: dst, Gw: gw, Protocol: Protocol}, nil
}

// replace is `ip route replace <PodCIDR> via <Via> proto 158`: it adds the
// route, or changes the next hop of the one that is there.
func (netlinkKernel) replace(r NodeRoute) error {
	nr, err := toNetlink(r)
	if err != nil {
		return err
	}
	if err := netlink.RouteReplace(nr); err != nil {
		return fmt.Errorf("ip route replace %s via %s: %w", r.PodCIDR, r.Via, err)
	}
	return nil
}

func (netlinkKernel) remove(r NodeRoute) error {
	nr, err := toNetlink(r)
	if err != nil {
		return err
	}
	if err := netlink.RouteDel(nr); err != nil {
		return fmt.Errorf("ip route del %s via %s: %w", r.PodCIDR, r.Via, err)
	}
	return nil
}
