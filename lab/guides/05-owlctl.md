# Guide 5: owlctl

**Goal:** ask one tool for a pod's whole network story, see what `ADD` would
do before it does it, and use both to find something that was broken on
purpose.

`owlctl` runs on your machine. It finds a pod's node through the Kubernetes
API and reads the agent on that node through the API server, so it needs
only your kubeconfig. Outside the lab, name the cluster with `--context`.

## Run it

```sh
make lab            # skip if the lab is up
make lab-observe    # OwlCNI, Jaeger and Prometheus
make build          # bin/owlctl

kubectl --context kind-owlcni run web-1 --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker","terminationGracePeriodSeconds":1}}' -- sleep 3600
bin/owlctl explain pod/web-1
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
  compares that record with the kernel. It is the comparison `CHECK` makes.
- **How it was built:** the steps of the `ADD` for this pod, with their
  duration, and the trace ID with a link for Jaeger (keep
  `kubectl --context kind-owlcni -n owlcni-system port-forward deploy/jaeger 16686`
  running to open it).

The lists behind it:

```sh
bin/owlctl leases                              # every pod address, on every node
bin/owlctl routes                              # every node's routes, wanted against installed
bin/owlctl events --pod default/web-1 --full   # the steps with the state before and after
bin/owlctl explain pod/web-1 -o json           # the agent's answer, unchanged
```

## A dry run

```sh
bin/owlctl explain --dry-run node/owlcni-worker
```

It prints what `ADD` would do for a new pod on that node: each step with the
state now and the state it would leave, and at the end the address the pod
would get. Nothing is changed. Check: `bin/owlctl leases --node owlcni-worker`
shows the same leases as before.

The dry run is not a second, simplified description of `ADD`. It is the real
code with one difference: no step's change is carried out. So it shows what
this node would really do, with its real leases and its real bridge.

Without Kubernetes, `make test-cnitool` starts with the same dry run, asked
for with `OWLCNI_EXPLAIN=1`.

## Break it and find out why

**Pull a cable.** Take the node's end of `web-1`'s veth pair out of the
bridge, then ask:

```sh
V=$(bin/owlctl explain pod/web-1 -o json | jq -r .attachment.host.name)
./lab/lab.sh exec owlcni-worker ip link set "$V" nomaster
bin/owlctl explain pod/web-1
```

"Interfaces" now says `NOT plugged into a bridge`, and "Recorded state and
live state" lists one difference. The pod is still `Running`: Kubernetes does
not know. Put the cable back and ask again:

```sh
./lab/lab.sh exec owlcni-worker ip link set "$V" master owl0
```

**Delete a route.**

```sh
C=$(kubectl --context kind-owlcni get node owlcni-worker2 -o jsonpath='{.spec.podCIDR}')
./lab/lab.sh exec owlcni-worker ip route del "$C"
bin/owlctl routes --node owlcni-worker; echo "exit code $?"
```

The route shows as `MISSING from the kernel` and the exit code is 3. Wait half
a minute and run it again: the agent compares the routes with the cluster
every 30 seconds and has put it back. The repair is in the event log:

```sh
bin/owlctl events --node owlcni-worker --verb routes
```

Clean up: `kubectl --context kind-owlcni delete pod web-1`.

More exercises come in Milestone 7.
