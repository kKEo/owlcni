# Guide 6: Two ways across nodes

**Goal:** send the same ping over plain routes and over a VXLAN tunnel, and
read from the events and the kernel's tables what differs.

Both are routing modules of the agent behind one Go interface,
`route.Router` in [`pkg/route/route.go`](../../pkg/route/route.go): take the
list of other nodes, make the kernel match it.

## Run it: static routes

```sh
make lab                         # skip if the lab is up
make lab-install ROUTING=static
make build

kubectl --context kind-owlcni run owl-a --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker","terminationGracePeriodSeconds":1}}' -- sleep 3600
kubectl --context kind-owlcni run owl-b --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker2","terminationGracePeriodSeconds":1}}' -- sleep 3600
B=$(kubectl --context kind-owlcni get pod owl-b -o jsonpath='{.status.podIP}')
kubectl --context kind-owlcni exec owl-a -- ping -c 2 "$B"

bin/owlctl routes
make lab-state NODE=owlcni-worker
```

One route per other node, with that node as the next hop:
`10.244.2.0/24 via <address of owlcni-worker2> dev eth0`. The packet leaves
the node as it left the pod; the node on the way only has to be a neighbour.

## Run it: VXLAN

```sh
make lab-install ROUTING=vxlan
kubectl --context kind-owlcni delete pod owl-a owl-b
# start owl-a and owl-b again as above, set B again, ping again

bin/owlctl routes
make lab-state NODE=owlcni-worker
```

The pods are made again because their MTU changes: `owlctl explain pod/owl-a`
shows the bridge with MTU 1450 now.

`make lab-state` has a new part for the tunnel interface `owlvx0`, and the
route looks different: `10.244.2.0/24 via 10.244.2.0 dev owlvx0 onlink`. The
gateway is not a node any more. Three lookups replace the one:

| Question | Table | Entry |
| --- | --- | --- |
| Which gateway for `10.244.2.x`? | routes | `10.244.2.0/24 via 10.244.2.0 dev owlvx0 onlink` |
| Which MAC has `10.244.2.0`? | ARP (`ip neigh`) | `10.244.2.0 lladdr 0a:59:0a:f4:02:00` |
| Which node has that MAC? | FDB (`bridge fdb`) | `0a:59:0a:f4:02:00 dst <address of owlcni-worker2>` |

With the third answer the node wraps the pod's packet (Ethernet header and
all) into a UDP packet to port 4789 of the other node. That node unwraps it
and delivers it to its bridge.

Watch the tunnel carry the ping:

```sh
./lab/lab.sh exec owlcni-worker cat /sys/class/net/owlvx0/statistics/tx_packets
kubectl --context kind-owlcni exec owl-a -- ping -c 5 "$B"
./lab/lab.sh exec owlcni-worker cat /sys/class/net/owlvx0/statistics/tx_packets   # at least 5 more
```

## Side by side

```sh
bin/owlctl events --node owlcni-worker --verb routes --full
```

The log holds both modules' work, because you switched:

| | static | vxlan |
| --- | --- | --- |
| Steps for the node itself | none | `vxlan.device.ensure` |
| Steps per other node | `route.add` | `vxlan.peer.add` |
| `after` of that step | the route | the route, the ARP entry and the FDB entry |
| At the switch | `vxlan.device.remove`, then `route.add` | `vxlan.peer.change`: the old routes are replaced |

In Jaeger (`make lab-observe`) the same shows as two `ROUTES` traces of
different shape. The traces of `CNI ADD` are identical in both modes: a pod
is connected to its node the same way, whatever lies between the nodes.

What each costs and needs:

- **Static** adds nothing to a packet, but the other node must be a direct
  neighbour. The kernel refuses a next hop it cannot reach in one step.
- **VXLAN** works over any network that carries UDP between the nodes, costs
  50 bytes of every packet (so pods get an MTU of 1450) and needs three
  entries per node instead of one.
- Neither is authenticated or encrypted.

## Test both

```sh
make test-e2e ROUTING=static
make test-e2e ROUTING=vxlan
```

The same tests, plus one that checks the difference: with VXLAN the tunnel's
packet counter must rise during a ping across nodes, with static routes the
tunnel interface must not exist.

Clean up: `kubectl --context kind-owlcni delete pod owl-a owl-b` and
`make lab-install ROUTING=static`.

## Break it and find out why

Written in Milestone 7.
