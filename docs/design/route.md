# pkg/route: routes between nodes

**Status:** design only. Built in Milestone 4.

The first routing module is **static**: on every node, one route per other
node, `<their PodCIDR> via <their node IP>`. It works in kind because all nodes
share one container network (one L2 segment).

## Interface (draft)

```go
type Router interface {
    Sync(ctx context.Context, nodes []NodeRoute) error // desired state in, diff applied
    List(ctx context.Context) ([]NodeRoute, error)
}
```

`Sync` takes the full desired state and emits one event per route added or
removed, so a learner sees exactly what changed when a node joins or leaves.

A VXLAN module (Milestone 6) implements the same interface.
