# Guide 4: The agent and pods on different nodes

**Goal:** see what the agent does on a node, follow a packet from a pod on one
node to a pod on another, and find out what happens when the agent, or
something the agent set up, is gone.

**You need:** any lab; this guide installs what it needs.

## The picture

```
 owlcni-worker (10.89.0.4)                    owlcni-worker2 (10.89.0.3)
 pod owl-a 10.244.1.2                         pod owl-b 10.244.2.2
      | veth                                       | veth
 bridge owl0 10.244.1.1                       bridge owl0 10.244.2.1
      |  route: 10.244.2.0/24 via 10.89.0.3        |  route: 10.244.1.0/24 via 10.89.0.4
     eth0 ------------- the nodes' network ------ eth0
```

The addresses differ from lab to lab, the pod ranges too; `make lab-status`
shows yours. The text below uses the ones of the picture.

Two programs share the work on each node:

- **The plugin** `/opt/cni/bin/owlcni` lives for one call. The runtime starts
  it, it hands the call to the agent over `/run/owlcni/agent.sock`, prints
  the agent's answer and exits.
- **The agent** `owlcni-agent` runs as long as the node does. It does the
  work of each call, keeps the routes, sends the traces and counts.

## Run it

```sh
make lab
make lab-install ROUTING=static   # builds the agent's image and starts it on every node
make build
make lab-logs                     # what each agent did when it started
```

Each agent logs, in order: its node and pod range, the plugin it installed,
the socket, the HTTP port, and last the CNI config. The config comes last on
purpose: the runtime calls the node's network ready as soon as that file
exists.

One pod on each worker:

```sh
kubectl --context kind-owlcni run owl-a --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker","terminationGracePeriodSeconds":1}}' -- sleep 3600
kubectl --context kind-owlcni run owl-b --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker2","terminationGracePeriodSeconds":1}}' -- sleep 3600
kubectl --context kind-owlcni wait --for=condition=Ready pod/owl-a pod/owl-b --timeout=120s
kubectl --context kind-owlcni get pods -o wide

B=$(kubectl --context kind-owlcni get pod owl-b -o jsonpath='{.status.podIP}')
kubectl --context kind-owlcni exec owl-a -- ping -c 2 "$B"
kubectl --context kind-owlcni exec owl-a -- nslookup kubernetes.default.svc.cluster.local
```

The ping crosses two nodes. The name lookup goes to a Service (cluster DNS)
whose pods run on some node: both work now.

## What to look at

**The routes.** One per other node: `<its PodCIDR> via <its address>`. They
carry the mark `proto 158`, which is how OwlCNI knows its own routes from
others:

```sh
./lab/lab.sh exec owlcni-worker ip route show proto 158
bin/owlctl --context kind-owlcni routes
```

**How they got there.** The agent watches the cluster's nodes. In the event
log the routes are steps of a trace named `ROUTES`, and the node's setup is a
trace named `NODE SETUP`:

```sh
bin/owlctl --context kind-owlcni events --node owlcni-worker --verb "NODE SETUP" --full
bin/owlctl --context kind-owlcni events --node owlcni-worker --verb ROUTES --limit 4
```

- `node.forwarding.enable`: `ip_forward` goes from `0` to `1`. Without it the
  node drops every packet that is not for itself.
- `node.nat.apply`: OwlCNI's two NAT rules. Read them, with their comments:

  ```sh
  ./lab/lab.sh exec owlcni-worker nft list table ip owlcni
  ```

- `route.add`: one per other node.

**The packet path** of the ping, hop by hop:

1. `owl-a` has one route, the default via `10.244.1.1`, so the packet goes
   out of `eth0`, through the veth pair, onto the bridge `owl0`.
2. The node owns `10.244.1.1`. It looks up `10.244.2.x`, finds the route via
   the other node's address and forwards the packet out of its `eth0`.
3. `owlcni-worker2` looks up `10.244.2.x`: that is its own bridge. It sends
   the packet onto `owl0`, and the bridge delivers it to the pod's veth.
4. The answer takes the same way back. Neither address is changed on the
   way: `owl-b` sees `owl-a`'s real address.

**The agent's own view.** Each agent serves its node's state, read-only. It
is what `owlctl` reads:

```sh
kubectl --context kind-owlcni get --raw /api/v1/nodes/owlcni-worker:9477/proxy/state
```

**What Kubernetes was told.** The pod's events end with one from
`owlcni-agent`: `NetworkAttached`, with the address, the interfaces and the
trace ID.

```sh
kubectl --context kind-owlcni describe pod owl-a | tail -3
```

## Break it and find out why

**Take the agent away.**

```sh
kubectl --context kind-owlcni -n owlcni-system delete daemonset owlcni-agent
sleep 40
make lab-status
```

Every node is `NotReady`, and the reason is OwlCNI's own sentence: the plugin
answered `STATUS` with "the OwlCNI agent on this node is not running" and the
commands to check. Kubernetes will not put new pods on such a node. Compare
that with the node in [guide 0](00-foundations.md) that called itself ready
with a plugin that did not exist.

The pods that run are not affected:

```sh
kubectl --context kind-owlcni exec owl-a -- ping -c 2 "$B"
```

Interfaces and routes are in the kernel. The agent built them; it is not
needed to keep them. Bring it back:

```sh
make lab-install ROUTING=static
```

**Switch forwarding off.** The agent switched `ip_forward` on when it
started. Undo that on one node:

```sh
./lab/lab.sh exec owlcni-worker sysctl -w net.ipv4.ip_forward=0
kubectl --context kind-owlcni exec owl-a -- ping -c 2 -W 1 "$B" || echo "no answer across nodes"
GW=$(kubectl --context kind-owlcni exec owl-a -- ip route | awk '/^default/ {print $3}')
kubectl --context kind-owlcni exec owl-a -- ping -c 1 "$GW"
```

Across nodes nothing answers, but the gateway does: the node still takes
packets that are *for* it, it only refuses to pass packets *on*. Nothing in
Kubernetes notices; the node stays `Ready`. The routes are checked every 30
seconds, this switch is not: the agent sets it once, when it starts. So
restart the agent of that node and read what it did:

```sh
kubectl --context kind-owlcni -n owlcni-system delete pod -l app=owlcni-agent \
  --field-selector spec.nodeName=owlcni-worker
kubectl --context kind-owlcni -n owlcni-system rollout status daemonset/owlcni-agent --timeout=120s
kubectl --context kind-owlcni exec owl-a -- ping -c 2 "$B"
bin/owlctl --context kind-owlcni events --node owlcni-worker --verb "NODE SETUP" --limit 1 --full
```

`node.forwarding.enable`, from `"0"` to `"1"`, at the time of the restart. A
question to think about: should the agent check this as often as the routes?
What would it cost, and what would a learner stop seeing?

## Clean up

```sh
kubectl --context kind-owlcni delete pod owl-a owl-b
```

## Test it all

`make test-e2e` runs these checks and more against the lab.
[`test/e2e/e2e_test.go`](../../test/e2e/e2e_test.go) uses kubectl for
everything, so each step can be repeated by hand.

Next: [guide 5](05-owlctl.md) asks one tool for the whole story.
