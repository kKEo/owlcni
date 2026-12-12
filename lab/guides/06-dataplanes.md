# Guide 6: Two ways across nodes

**Goal:** send the same ping over plain routes and over a VXLAN tunnel, read
from the events and the kernel's tables what differs, and break the tunnel.

**You need:** any lab; this guide switches its routing module back and forth.

Both are routing modules of the agent behind one Go interface,
`route.Router` in [`pkg/route/route.go`](../../pkg/route/route.go): take the
list of other nodes, make the kernel match it.

## Run it: static routes

```sh
make lab
make lab-install ROUTING=static
make build

kubectl --context kind-owlcni run owl-a --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker","terminationGracePeriodSeconds":1}}' -- sleep 3600
kubectl --context kind-owlcni run owl-b --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker2","terminationGracePeriodSeconds":1}}' -- sleep 3600
kubectl --context kind-owlcni wait --for=condition=Ready pod/owl-a pod/owl-b --timeout=120s
B=$(kubectl --context kind-owlcni get pod owl-b -o jsonpath='{.status.podIP}')
kubectl --context kind-owlcni exec owl-a -- ping -c 2 "$B"

bin/owlctl --context kind-owlcni routes
make lab-state NODE=owlcni-worker
```

One route per other node, with that node as the next hop:
`10.244.2.0/24 via <address of owlcni-worker2> dev eth0`. The packet leaves
the node as it left the pod; the node on the way only has to be a neighbour.

## Run it: VXLAN

```sh
make lab-install ROUTING=vxlan
kubectl --context kind-owlcni delete pod owl-a owl-b
kubectl --context kind-owlcni run owl-a --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker","terminationGracePeriodSeconds":1}}' -- sleep 3600
kubectl --context kind-owlcni run owl-b --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker2","terminationGracePeriodSeconds":1}}' -- sleep 3600
kubectl --context kind-owlcni wait --for=condition=Ready pod/owl-a pod/owl-b --timeout=120s
B=$(kubectl --context kind-owlcni get pod owl-b -o jsonpath='{.status.podIP}')
kubectl --context kind-owlcni exec owl-a -- ping -c 2 "$B"

bin/owlctl --context kind-owlcni routes
make lab-state NODE=owlcni-worker
kubectl --context kind-owlcni exec owl-a -- cat /sys/class/net/eth0/mtu
```

The pods are made again because their MTU changes: it is 1450 now, 50 bytes
less than the nodes', to leave room for the tunnel's headers.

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
bin/owlctl --context kind-owlcni events --node owlcni-worker --verb routes --full --limit 8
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

## Break it and find out why

The tunnel needs all three entries. Take away the middle one for
`owlcni-worker2`, the ARP entry of its tunnel end (the first address of its
pod range):

```sh
C=$(kubectl --context kind-owlcni get node owlcni-worker2 -o jsonpath='{.spec.podCIDR}')
./lab/lab.sh exec owlcni-worker ip neigh del "${C%/*}" dev owlvx0
kubectl --context kind-owlcni exec owl-a -- ping -c 2 -W 1 "$B" || echo "no answer through the tunnel"
bin/owlctl --context kind-owlcni routes --node owlcni-worker || echo "exit code $?"
```

No answer, and `owlctl routes` shows the peer as `MISSING from the kernel`
although its route is still there: a peer counts only with all three entries.
The node knows which gateway to use but not which MAC it has, and it cannot
ask: the tunnel interface was created with `nolearning`, and there is nobody
on it to answer a broadcast. With static routes the kernel finds out a
neighbour's MAC by itself; here OwlCNI must provide it.

The agent's next comparison, at most 30 seconds later, repairs it:

```sh
sleep 35
kubectl --context kind-owlcni exec owl-a -- ping -c 2 "$B"
bin/owlctl --context kind-owlcni events --node owlcni-worker --verb routes --limit 1 --full
```

The repair is a `vxlan.peer.change` that writes all three entries again.

Try the other two: delete the FDB entry (`bridge fdb show dev owlvx0` lists
them, `bridge fdb del <MAC> dev owlvx0 dst <node address>` removes one), or
the route. Does the ping fail the same way each time? Does `owlctl routes`
tell them apart?

## Test both

```sh no-check
make test-e2e ROUTING=static
make test-e2e ROUTING=vxlan
```

The same tests, plus one that checks the difference: with VXLAN the tunnel's
packet counter must rise during a ping across nodes, with static routes the
tunnel interface must not exist.

## Clean up

```sh
kubectl --context kind-owlcni delete pod owl-a owl-b
make lab-install ROUTING=static
```

This was the last guide. For the whole story in one go, run `make demo`.
