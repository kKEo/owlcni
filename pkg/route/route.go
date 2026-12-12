package route

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/kKEo/owlcni/pkg/observe"
)

// ErrUnsupported is returned on systems other than Linux.
var ErrUnsupported = errors.New("routes can only be programmed on Linux")

// Protocol marks the routes OwlCNI owns in the kernel's table. Every route
// carries a "protocol": a number that says who installed it (`ip route`
// prints it as "proto 158"). Sync only ever looks at and removes routes with
// this number, so it cannot touch a route somebody else made.
const Protocol = 158

// NodeRoute is the way to the pods of one other node.
type NodeRoute struct {
	// Node is the name of that node. It is for people; the kernel does not
	// know it, so List cannot fill it in.
	Node string `json:"node,omitempty"`
	// PodCIDR is the range that node's pods get their addresses from.
	PodCIDR string `json:"pod_cidr"`
	// Via is the address of that node: the next hop.
	Via string `json:"via"`
}

// Router makes the node's routes to other nodes' pods match a desired list.
//
// It is the seam a learner can replace: the static module below and the
// VXLAN module of Milestone 6 both implement it.
type Router interface {
	// Sync takes the full desired state and applies the difference.
	Sync(ctx context.Context, desired []NodeRoute) error
	// List returns the routes that are installed now.
	List(ctx context.Context) ([]NodeRoute, error)
}

// kernel is the part of the routing table Static needs. Linux implements it
// with netlink; tests use a map.
type kernel interface {
	list() ([]NodeRoute, error)
	replace(NodeRoute) error
	remove(NodeRoute) error
}

// Static programs one plain route per other node. It works when all nodes
// share one L2 segment, as they do in kind: the next hop must be a direct
// neighbour, because a router in between would not know the pod ranges.
type Static struct {
	Recorder *observe.Recorder
	kernel   kernel
}

var _ Router = (*Static)(nil)

// List returns OwlCNI's routes, ordered by PodCIDR.
func (s *Static) List(_ context.Context) ([]NodeRoute, error) {
	if s.kernel == nil {
		return nil, ErrUnsupported
	}
	routes, err := s.kernel.list()
	if err != nil {
		return nil, err
	}
	sort.Slice(routes, func(i, j int) bool { return routes[i].PodCIDR < routes[j].PodCIDR })
	return routes, nil
}

// Sync adds the routes that are missing, changes those that point at the
// wrong node and removes those no node stands for any more. Every change is
// one step, so a learner sees exactly what a joining or leaving node does to
// this node. When nothing differs, Sync records nothing.
//
// It carries on after an error and returns all of them: one bad route must
// not keep the node from reaching the other nodes.
func (s *Static) Sync(ctx context.Context, desired []NodeRoute) error {
	have, err := s.List(ctx)
	if err != nil {
		return fmt.Errorf("read the node's routes: %w", err)
	}
	add, change, remove, current := diff(have, desired)
	if len(add)+len(change)+len(remove) == 0 {
		return nil
	}

	ctx, end := s.Recorder.StartTask(ctx, "ROUTES")
	var errs []error
	for _, r := range add {
		errs = append(errs, s.Recorder.Step(ctx, "route.add", r.PodCIDR, nil, func(context.Context) (any, error) {
			return r, s.kernel.replace(r)
		}))
	}
	for _, r := range change {
		errs = append(errs, s.Recorder.Step(ctx, "route.change", r.PodCIDR, current[r.PodCIDR], func(context.Context) (any, error) {
			return r, s.kernel.replace(r)
		}))
	}
	for _, r := range remove {
		errs = append(errs, s.Recorder.Step(ctx, "route.remove", r.PodCIDR, r, func(context.Context) (any, error) {
			return nil, s.kernel.remove(r)
		}))
	}
	err = errors.Join(errs...)
	end(err)
	return err
}

// diff compares the routes a node has with the routes it should have, by
// pod range. change holds the desired form of routes whose next hop differs;
// current maps each pod range to what is there now.
func diff(have, desired []NodeRoute) (add, change, remove []NodeRoute, current map[string]NodeRoute) {
	current = map[string]NodeRoute{}
	for _, r := range have {
		current[r.PodCIDR] = r
	}
	want := map[string]NodeRoute{}
	for _, r := range desired {
		want[r.PodCIDR] = r
	}
	for cidr, w := range want {
		c, ok := current[cidr]
		switch {
		case !ok:
			add = append(add, w)
		case c.Via != w.Via:
			change = append(change, w)
		}
	}
	for cidr, c := range current {
		if _, ok := want[cidr]; !ok {
			remove = append(remove, c)
		}
	}
	for _, l := range [][]NodeRoute{add, change, remove} {
		sort.Slice(l, func(i, j int) bool { return l[i].PodCIDR < l[j].PodCIDR })
	}
	return add, change, remove, current
}
