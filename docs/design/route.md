# pkg/route: routes between nodes

**Status:** static routes, forwarding and NAT built in Milestone 4 (`pkg/route`).

The first routing module is **static**: on every node, one route per other
node, `<their PodCIDR> via <their node IP>`. It works in kind because all nodes
share one container network (one L2 segment).

## Interface

```go
type Router interface {
    Sync(ctx context.Context, nodes []NodeRoute) error // desired state in, diff applied
    List(ctx context.Context) ([]NodeRoute, error)
}
```

`Sync` takes the full desired state and emits one event per route added or
removed, so a learner sees exactly what changed when a node joins or leaves.

A VXLAN module (Milestone 6) implements the same interface.

## As built (Milestone 4)

- `Static.Sync` reads OwlCNI's routes from the kernel, compares them with the
  desired list and applies the difference as steps: `route.add`,
  `route.change` (the node got another address) and `route.remove`. The steps
  of one sync share one trace, `ROUTES`. A sync that finds no difference
  records nothing. It carries on after an error and reports all of them.
- **Ownership:** every route OwlCNI installs carries the kernel's "protocol"
  number 158 (`ip route show proto 158`). `Sync` only lists and removes routes
  with that number, so it cannot touch anybody else's.
- **Who calls it:** the agent's route controller (`internal/daemon/routes.go`)
  watches the cluster's nodes. Any change to any node wakes it; it then
  builds the full desired list (every other node that has a PodCIDR and an
  internal address) and calls `Sync`. It also syncs every 30 seconds, which
  puts back a route somebody deleted by hand.
- **Forwarding** (`Node.EnableForwarding`, step `node.forwarding.enable`):
  writes `1` to `/proc/sys/net/ipv4/ip_forward` when it is not already there.
- **NAT** (`Node.ApplyNAT`, step `node.nat.apply`): OwlCNI's own nftables
  table `ip owlcni`, written with `nft -f` as one transaction and only when
  it differs. Read it with `nft list table ip owlcni`. Two rules:
  1. *Service backend on the same node*: traffic that came in from the
     bridge, was rewritten by kube-proxy to a pod and goes out to the same
     bridge gets the node's address as source. Otherwise the backend would
     answer the client directly across the bridge, the node could not turn
     the backend's address back into the Service's, and the client would drop
     the answer. The usual fix is the `br_netfilter` kernel module; this rule
     needs no module. Its price: such a backend sees the node's address as
     the client.
  2. *Leaving the pod network*: traffic from a pod address to anything outside
     the cluster's pod range leaves with the node's address. Pod-to-pod
     traffic keeps both addresses, across nodes too.
- The agent's image contains `nft`; the rules are text on purpose, so that the
  event shows exactly what `nft list` prints.
- Static routes need all nodes on one L2 segment: the kernel refuses a next
  hop that is not a direct neighbour (tested in `route_linux_test.go`).
