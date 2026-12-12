# pkg/route: routes between nodes

**Status:** static routes, forwarding and NAT built in Milestone 4; VXLAN in Milestone 6 (`pkg/route`).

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

The VXLAN module (Milestone 6) implements the same interface.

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

## As built (Milestone 6): VXLAN

- **Choosing:** the agent's `OWLCNI_ROUTING` is `static` (default) or `vxlan`;
  in the lab `make lab-install ROUTING=vxlan`. It is the agent's setting, not
  a key of the conflist as first planned: the plugin has no use for it.
- **The tunnel interface** is `owlvx0` on every node: VNI 4242, UDP port 4789,
  local address the node's, `nolearning`, MTU 50 below the node's interface.
  Step `vxlan.device.ensure`.
- **Nothing is negotiated.** A node's tunnel end ("VTEP") has the first
  address of its pod range (`10.244.2.0` for `10.244.2.0/24`, which no pod
  gets) and the MAC `0a:59` plus the bytes of that address. Every node can
  work both out for every other node from the node list alone.
- **Three entries per other node**, written by `vxlan.peer.add` as one step
  whose event shows all three as text:
  - route: `10.244.2.0/24 via 10.244.2.0 dev owlvx0 onlink` (which gateway?)
  - ARP: `10.244.2.0 lladdr 0a:59:0a:f4:02:00` (which MAC has it?)
  - FDB: `0a:59:0a:f4:02:00 dst 10.89.0.3` (which node has that MAC?)
  `vxlan.peer.change` rewrites them when a node's address changed or an entry
  is missing; `vxlan.peer.remove` takes them away.
- **Same shape as static:** `Sync` applies only the difference, in one
  `ROUTES` trace, and `List` returns a peer only when all three entries are
  right, so `owlctl routes` shows a damaged peer as missing and the next sync
  repairs it.
- **Pod MTU:** with VXLAN the agent writes `mtu` into the conflist (the node
  interface's MTU minus 50), so new pods get 1450. Pods made before a switch
  keep their old MTU until they are recreated.
- **Switching:** each module takes over what the other left. VXLAN replaces
  static routes (they carry the same `proto 158`); the static module deletes
  `owlvx0` at start (step `vxlan.device.remove`), which removes every tunnel
  entry with it.
- **NAT is unchanged.** Tunnelled pod traffic keeps the pods' addresses.
- **Known limit: the tunnel is not authenticated or encrypted.** Any host
  that can send UDP to port 4789 of a node can inject packets into the pod
  network, as with every plain VXLAN setup. Fine for a lab network; elsewhere
  restrict that port to the nodes with a firewall, or use an encrypted
  tunnel.

## Not built

- Network policy (`pkg/policy`), the optional part of Milestone 6.
