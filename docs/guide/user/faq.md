# Questions and troubleshooting

Find your question or the message you see. Each answer starts with the cause, then the fix.

## The nodes are NotReady after `make lab`

That is expected. A fresh practice cluster has no pod network, and Kubernetes marks nodes
without one as not ready. Run `make lab-install`; the nodes turn `Ready` within a minute.

## `lab: 'kind' is not installed (see README, Prerequisites)`

A program the lab needs is missing; the message names it (`kind`, `kubectl`, `podman` or
`go`). Install it from the links in the [quick start](quick-start.md) and run the command
again.

## `lab: only 1 of 3 nodes registered after 2 minutes.`

The practice nodes did not all start, most often because the container tool has too little
memory. On a Mac, check `podman machine inspect` and give the machine at least 4 GB. Then
start over with `make lab-reset`.

## `lab: the image build failed.`

OwlCNI's image could not be built. The first build downloads two things, so the usual
cause is no internet connection. The message prints the exact command to run by hand to
see the real reason.

## A node shows "the OwlCNI agent on this node is not running"

The agent on that node has stopped, so the node cannot connect new pods. Pods that are
already running keep working. Look at the agents and their logs:

```bash
kubectl --context kind-owlcni -n owlcni-system get pods -o wide
make lab-logs
```

`make lab-install` starts the agents again.

## A pod stays in ContainerCreating

OwlCNI could not connect the pod. Ask Kubernetes for the reason:

```bash
kubectl --context kind-owlcni describe pod web-1
```

The last lines carry OwlCNI's own message. If it says `failed on purpose`, the fault switch
from [Everyday use](everyday-use.md) is still on: run `make lab-install` to switch it off.
If it says there is `no free pod address left`, delete pods you do not need on that node.

## `owlctl found no usable kubeconfig`

`owlctl` could not find the settings that say how to reach a cluster. If the practice
cluster is not running, create it with `make lab`. If it is, name it:

```bash
bin/owlctl --context kind-owlcni leases
```

## `there is no pod "web-1" in namespace "default"`

The pod does not exist under that name, or it lives in another namespace. List all pods
with `kubectl --context kind-owlcni get pods -A` and pass the namespace with `-n`.

## `OwlCNI on node ... has no address leased to pod ...`

OwlCNI did not connect this pod. Either the pod uses its node's own network (some system
pods do), or connecting it failed; `kubectl describe pod` tells which.

## `pod ... uses the network of its node`

This pod shares its node's network, so no network plugin is involved and there is nothing
to explain. Try a pod you started yourself.

## `the OwlCNI agent on node ... does not know "/..."`

`owlctl` and the agents in the cluster were built from different versions of the code.
Build both again:

```bash
make build
make lab-install
```

## Jaeger shows no traces

Either Jaeger is not installed, or the agents were started before it. Run
`make lab-observe`, which starts Jaeger and tells the agents where it is, then create a
new pod. Only requests made after that have traces.

## `owlctl routes` shows a route as MISSING

A route that the cluster needs is not in place on that node. The agent compares the routes
with the cluster every 30 seconds and puts a missing one back, so run the command again
after half a minute. If it stays missing, `make lab-logs` shows the agent's reason.

## Can I use OwlCNI in a real cluster?

No. It is a teaching tool; [Trust and privacy](trust.md) lists what it leaves out.

## Where do I ask a question or report a mistake?

Open an issue in the [repository](https://github.com/kKEo/owlcni/issues).
