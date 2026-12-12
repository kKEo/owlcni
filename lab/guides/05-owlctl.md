# Guide 5: owlctl

**Goal:** ask one tool for a pod's whole network story, see what `ADD` would
do before it does it, and use both to find something that was broken on
purpose.

**You need:** any lab, and `jq` for two of the commands.

`owlctl` runs on your machine. It finds a pod's node through the Kubernetes
API and reads the agent on that node through the API server, so it needs
only your kubeconfig. `--context` names the cluster; without it `owlctl`
uses the current context, like kubectl.

## Run it

```sh
make lab
make lab-install ROUTING=static
make build          # bin/owlctl

kubectl --context kind-owlcni run web-1 --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker","terminationGracePeriodSeconds":1}}' -- sleep 3600
kubectl --context kind-owlcni wait --for=condition=Ready pod/web-1 --timeout=120s
bin/owlctl --context kind-owlcni explain pod/web-1
```

## What to look at

`explain` answers five questions, in this order:

- **Address:** which address the pod has, from which range, since when, and
  for which container. That is the lease file.
- **Interfaces:** the pod's `eth0`, its other end on the node, and the bridge,
  each with its MAC and its state *right now*, read from the kernel.
- **Routes:** how this node reaches the pods of the other nodes, and whether
  the kernel has each route the cluster needs.
- **Recorded state and live state:** OwlCNI wrote down what it built. Here it
  compares that record with the kernel. It is the comparison the CNI verb
  `CHECK` makes.
- **How it was built:** the steps of the `ADD` for this pod, with their
  duration, and the trace ID with a link for Jaeger
  ([guide 3](03-observability.md) shows how to open it).

The lists behind it:

```sh
bin/owlctl --context kind-owlcni leases                               # every pod address, on every node
bin/owlctl --context kind-owlcni routes                               # every node's routes, wanted against installed
bin/owlctl --context kind-owlcni events --pod default/web-1 --full    # the steps with the state before and after
bin/owlctl --context kind-owlcni explain pod/web-1 -o json | jq .lease   # the agent's answer, unchanged
```

## A dry run

```sh
bin/owlctl --context kind-owlcni explain --dry-run node/owlcni-worker
bin/owlctl --context kind-owlcni leases --node owlcni-worker
```

The first command prints what `ADD` would do for a new pod on that node: each
step with the state now and the state it would leave, and at the end the
address the pod would get. Nothing is changed: the leases are the same as
before.

The dry run is not a second, simplified description of `ADD`. It is the real
code with one difference: no step's change is carried out. So it shows what
this node would really do, with its real leases and its real bridge.

Without Kubernetes, `make test-cnitool` starts with the same dry run, asked
for with `OWLCNI_EXPLAIN=1`.

## Break it and find out why

**Pull a cable.** Take the node's end of `web-1`'s veth pair out of the
bridge, then ask:

```sh
V=$(bin/owlctl --context kind-owlcni explain pod/web-1 -o json | jq -r .attachment.host.name)
./lab/lab.sh exec owlcni-worker ip link set "$V" nomaster
bin/owlctl --context kind-owlcni explain pod/web-1
kubectl --context kind-owlcni get pod web-1
```

"Interfaces" now says `NOT plugged into a bridge`, and "Recorded state and
live state" lists one difference. The pod is still `Running`: Kubernetes does
not know. Nothing repairs this by itself either; OwlCNI builds a pod's
network once, in `ADD`. Put the cable back and ask again:

```sh
./lab/lab.sh exec owlcni-worker ip link set "$V" master owl0
bin/owlctl --context kind-owlcni explain pod/web-1 | grep -A1 "Recorded state"
```

**Delete a route.**

```sh
C=$(kubectl --context kind-owlcni get node owlcni-worker2 -o jsonpath='{.spec.podCIDR}')
./lab/lab.sh exec owlcni-worker ip route del "$C"
bin/owlctl --context kind-owlcni routes --node owlcni-worker || echo "exit code $?"
```

The route shows as `MISSING from the kernel` and the exit code is 3, so a
script can test for it. Unlike the cable, this is repaired: the agent
compares the routes with the cluster every 30 seconds.

```sh
sleep 35
bin/owlctl --context kind-owlcni routes --node owlcni-worker
bin/owlctl --context kind-owlcni events --node owlcni-worker --verb routes --limit 3
```

The last `route.add` in the event log is the repair.

**Use up the addresses** (think first, then try). A node's range has 253
usable addresses. What will the dry run print for the 254th pod? You do not
need 253 pods to find out: the unit test `TestAddWhenTheSubnetIsFull` in
[`pkg/cni/verbs_test.go`](../../pkg/cni/verbs_test.go) uses a `/30`.

## Clean up

```sh
kubectl --context kind-owlcni delete pod web-1
```

Next: [guide 6](06-dataplanes.md) replaces the routes with a tunnel.
