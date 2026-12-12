package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	listers "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"

	"github.com/kKEo/owlcni/pkg/route"
)

// DesiredRoutes turns the cluster's nodes into this node's routes: one per
// other node that has both a pod range and an address. A node that has just
// joined may lack either for a moment; it gets its route on a later sync.
func DesiredRoutes(self string, nodes []*corev1.Node) []route.NodeRoute {
	var out []route.NodeRoute
	for _, n := range nodes {
		if n.Name == self || n.Spec.PodCIDR == "" {
			continue
		}
		ip := internalIP(n)
		if ip == "" {
			continue
		}
		out = append(out, route.NodeRoute{Node: n.Name, PodCIDR: n.Spec.PodCIDR, Via: ip})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PodCIDR < out[j].PodCIDR })
	return out
}

func internalIP(n *corev1.Node) string {
	for _, a := range n.Status.Addresses {
		if a.Type == corev1.NodeInternalIP {
			return a.Address
		}
	}
	return ""
}

// routeController keeps the node's routes in step with the cluster's nodes.
type routeController struct {
	self   string
	router route.Router
	lister listers.NodeLister
	synced cache.InformerSynced
	wake   chan struct{}
	// last is what the latest sync wanted; the state API shows it with the
	// node names the kernel does not keep.
	last func([]route.NodeRoute)
}

// newRouteController watches the cluster's nodes. Every change to any node
// wakes the controller; it then compares all nodes with the routing table.
// Comparing everything each time is simpler than tracking single changes,
// and it also repairs a route somebody deleted by hand.
func newRouteController(client kubernetes.Interface, self string, router route.Router, last func([]route.NodeRoute)) (*routeController, informers.SharedInformerFactory, error) {
	factory := informers.NewSharedInformerFactory(client, 0)
	nodes := factory.Core().V1().Nodes()
	c := &routeController{
		self:   self,
		router: router,
		lister: nodes.Lister(),
		synced: nodes.Informer().HasSynced,
		wake:   make(chan struct{}, 1),
		last:   last,
	}
	_, err := nodes.Informer().AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { c.poke() },
		UpdateFunc: func(any, any) { c.poke() },
		DeleteFunc: func(any) { c.poke() },
	})
	if err != nil {
		return nil, nil, fmt.Errorf("watch nodes: %w", err)
	}
	return c, factory, nil
}

// poke asks for a sync. Many pokes in a row cost one sync: the channel holds
// one token, and a sync always reads the latest state.
func (c *routeController) poke() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *routeController) sync(ctx context.Context) error {
	nodes, err := c.lister.List(labels.Everything())
	if err != nil {
		return fmt.Errorf("list nodes: %w", err)
	}
	want := DesiredRoutes(c.self, nodes)
	if c.last != nil {
		c.last(want)
	}
	return c.router.Sync(ctx, want)
}

// run syncs once the node list is loaded, then on every change and at least
// every resync interval, until ctx ends. The first sync's error is returned
// through ready so that the agent can refuse to start half-connected.
func (c *routeController) run(ctx context.Context, resync time.Duration, ready chan<- error) {
	if !cache.WaitForCacheSync(ctx.Done(), c.synced) {
		ready <- fmt.Errorf("the list of nodes did not load: %w", ctx.Err())
		return
	}
	ready <- c.sync(ctx)
	tick := time.NewTicker(resync)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.wake:
		case <-tick.C:
		}
		if err := c.sync(ctx); err != nil {
			slog.Error("routes to other nodes are not complete; pods on this node may not reach pods on those nodes. Check `ip route show proto 158` on the node against `kubectl get nodes -o wide`; the agent tries again in a moment",
				"error", err)
		}
	}
}
