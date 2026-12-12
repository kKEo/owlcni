# Everyday use

The things you will do most often, one at a time. Every command is run from the top folder
of the repository. The commands assume the practice cluster from the
[quick start](quick-start.md).

## Start and stop the practice cluster

Create the cluster and install OwlCNI:

```bash
make lab
make lab-install
```

See how it is doing:

```bash
make lab-status
```

Delete it when you are done. Nothing is left behind, and `make lab` brings a fresh one
back:

```bash
make lab-down
```

## See the whole story in five minutes

When you want an overview, or want to show OwlCNI to someone:

```bash
make demo
```

It starts a fresh cluster and walks through eight short chapters, stopping after each
until you press Enter. Every command it runs is printed first, so you can repeat any of
them yourself.

## Explain one pod

When you want to know how a pod is connected, or whether its connection is still intact:

```bash
bin/owlctl --context kind-owlcni explain pod/web-1
```

For a pod outside the `default` namespace, add `-n` and the namespace. The part
"Recorded state and live state" compares what OwlCNI wrote down when it connected the pod
with what the node has right now. If someone changed something by hand, the difference is
listed there.

## See what would happen, without doing it

When you want to read the steps for a new pod before any pod exists:

```bash
bin/owlctl --context kind-owlcni explain --dry-run node/owlcni-worker
```

This is a **dry run**: OwlCNI goes through the real steps for a pretend pod on that node,
shows the state now and the state each step would leave, and changes nothing.

## List addresses, routes and steps

Which pod has which address, on every node:

```bash
bin/owlctl --context kind-owlcni leases
```

How each node reaches the pods of the others, and whether every route is in place:

```bash
bin/owlctl --context kind-owlcni routes
```

The steps OwlCNI took for one pod, with the state before and after each:

```bash
bin/owlctl --context kind-owlcni events --pod default/web-1 --full
```

`bin/owlctl help` lists every command and option.

## Watch the steps as a picture

When you want to see the steps of one request on a timeline. This adds two web pages to
the cluster: Jaeger for traces and Prometheus for metrics.

```bash
make lab-observe
kubectl --context kind-owlcni -n owlcni-system port-forward deploy/jaeger 16686
```

Leave the second command running, open <http://localhost:16686> in your browser, choose
the service `owlcni` and open a trace named `CNI ADD`. Each bar is one step.
`owlctl explain` prints the address of the trace for a pod.

## Make a step fail on purpose

When you want to see what a failure looks like, and that OwlCNI cleans up after it. Name
any step from the list that `owlctl explain` prints:

```bash
make lab-install FAIL_STEP=iface.pod.route
```

New pods now stay in `ContainerCreating`, and `kubectl describe pod` shows OwlCNI's
message with the reason. Switch the fault off again with:

```bash
make lab-install
```

## Switch how packets cross between nodes

When you want to compare plain routes with a tunnel:

```bash
make lab-install ROUTING=vxlan
```

`ROUTING=static` switches back. `owlctl routes` shows which one each node uses. Pods
that existed before the switch should be deleted and created again.

## Learn it properly

The repository has seven [lab guides](https://github.com/kKEo/owlcni/blob/master/lab/guides/README.md), in the order OwlCNI was
built. Each one has a goal, the commands, what to look at, and something to break on
purpose with an explanation of what you then see.
