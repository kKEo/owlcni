# OwlCNI

OwlCNI is a Kubernetes CNI plugin built for learning. Every action it takes on
a node can be seen, traced back to the pod that caused it, and explained.
Clarity comes first; performance and feature breadth come second.

> **Status: Milestone 3, observability core.** Pods on the same node reach
> each other, and every step OwlCNI takes for a pod is a span in a trace and a
> line in an event log. Pods on different nodes do not reach each other yet:
> that needs the agent (Milestone 4). See the [milestones](#milestones).

## Prerequisites

- Go 1.26.8 or newer (the version in `go.mod`)
- [podman](https://podman.io/), [kind](https://kind.sigs.k8s.io/) and kubectl.
  podman runs the lab's nodes and the tests that need root on Linux, so both
  work from macOS too. On a Mac the lab uses the podman machine's rootful
  connection by itself; give the machine 4 GB of memory or more. Docker works
  as well: put `CONTAINER_TOOL=docker` in front of the `make` commands
- [golangci-lint](https://golangci-lint.run/) v2 for `make lint`

## Quick start

```sh
make build        # bin/owlcni, bin/owlcni-agent, bin/owlctl
make test         # unit tests, no root needed
make test-netns   # tests with real bridges and namespaces, in a privileged container
make test-cnitool # ADD, CHECK and DEL driven by cnitool, no Kubernetes involved
make lab          # 3-node kind cluster: 1 control plane, 2 workers, all NotReady
make lab-status   # nodes, their PodCIDRs, and the kubelet's reason for (Not)Ready
make lab-install  # copy owlcni and its config onto the nodes: they turn Ready
make lab-calls    # every CNI call the runtime made, as JSON
make lab-state    # each node's leases, attachment records and bridge
make lab-observe  # start Jaeger in the lab and send the plugin's traces to it
make lab-events   # every step OwlCNI took, with the state before and after
make lab-down     # delete the cluster
```

## Lab: why the nodes stay NotReady

After `make lab` you should see:

```
NAME                   STATUS     ROLES           ...
owlcni-control-plane   NotReady   control-plane
owlcni-worker          NotReady   <none>
owlcni-worker2         NotReady   <none>
```

That is expected, not a failure: nothing has installed a CNI plugin yet.

1. kind normally installs its own CNI, kindnet. [`lab/kind-config.yaml`](lab/kind-config.yaml)
   sets `disableDefaultCNI: true`, so no CNI plugin and no config file exist in
   `/etc/cni/net.d` on any node.
2. The container runtime (containerd) reports that its network is not ready
   when it finds no CNI config.
3. The kubelet turns that into the node condition `Ready=False` with the
   message `container runtime network not ready: NetworkReady=false
   reason:NetworkPluginNotReady message:Network plugin returns error: cni plugin
   not initialized`. `make lab-status` prints it for each node.
4. NotReady nodes carry the `node.kubernetes.io/not-ready` taint, so ordinary
   pods such as CoreDNS stay `Pending`. Only host-network pods (the API server,
   etcd, kube-proxy) run.

Look for yourself:

```sh
./lab/lab.sh exec owlcni-worker ls /etc/cni/net.d    # empty
kubectl --context kind-owlcni -n kube-system get pods  # coredns Pending
kubectl --context kind-owlcni describe node owlcni-worker | grep -A3 Taints
```

The nodes still get a PodCIDR (`10.244.x.0/24`) from the controller manager,
because the cluster has `podSubnet: 10.244.0.0/16`. OwlCNI's IPAM will use it.

## Lab: installing the plugin and reading the conversation

`make lab-install` copies the plugin to `/opt/cni/bin/owlcni` and
[`lab/10-owlcni.conflist`](lab/10-owlcni.conflist) to `/etc/cni/net.d` on every
node, with the node's own PodCIDR as `subnet`. The runtime now finds a CNI
config, reports its network as ready, and the nodes turn `Ready`.

Every call the runtime makes is recorded:

```sh
make lab-calls NODE=owlcni-worker
```

[lab/guides/01-hello-cni.md](lab/guides/01-hello-cni.md) walks through it.

## Lab: pods on one node

For each pod, `ADD` leases an address from the node's range and connects the
pod to the node bridge `owl0` with a veth pair. Two pods on the same node can
reach each other and their gateway; `make lab-state` shows the leases, the
records and the bridge ports, and deleting the pods removes all of them.
[lab/guides/02-single-node.md](lab/guides/02-single-node.md) walks through it.

What does not work yet, and why: a pod cannot reach a pod on another node,
because no node has a route to another node's pod range. Pods that need the
API server or DNS across nodes may therefore not become ready. Routes
arrive with the agent in Milestone 4.

## Lab: watching OwlCNI work

`make lab-observe` starts Jaeger in the lab and tells the plugin on every node
to send its traces there. From then on each `ADD`, `DEL` and `CHECK` is one
trace with a span per step (`ipam.allocate`, `iface.veth.create`, ...), and
`make lab-events` prints the same steps with the state before and after.

To see a failure, break one step on purpose:

```sh
make lab-install FAIL_STEP=iface.pod.route   # every ADD now fails at that step
make lab-install                             # switch the fault off again
```

[lab/guides/03-observability.md](lab/guides/03-observability.md) walks through it.

## Repository layout

```
cmd/owlcni/        plugin binary called by the runtime (thin: parse, forward, return)
cmd/owlcni-agent/  DaemonSet agent: installs binary and config, owns node state
cmd/owlctl/        explain and inspect tool
pkg/cni/           spec types, verb dispatch, version handling
pkg/ipam/          IPAM interface + file-backed allocator
pkg/iface/         veth, bridge and netns setup
pkg/route/         routing modules: static (first), vxlan (later)
pkg/observe/       traces, events, metrics: shared by all modules
pkg/policy/        later, optional
deploy/            DaemonSet, RBAC, CNI config, Jaeger and Prometheus manifests
lab/               kind config, scripts, guides per milestone
docs/design/       one short design note per module
```

Start with [docs/design/README.md](docs/design/README.md).

## Milestones

| # | Milestone | Done when |
| --- | --- | --- |
| 0 | Foundations | `make lab` brings up 3 NotReady nodes and this README explains why |
| 1 | Hello, CNI | A learner can read the exact runtime-to-plugin conversation for one pod |
| 2 | Single-node pod networking | Two pods on one node ping each other; deleting them frees IPs and interfaces |
| 3 | **Observability core** (this tree) | Every pod has a trace with a span per step; failures show as failed spans |
| 4 | Agent and multi-node | Pods on different nodes talk; `STATUS` is not ready until the agent is up |
| 5 | owlctl and the packet path | `owlctl explain pod/web-1` prints the full story with trace links |
| 6 | Alternative dataplanes | The same tests pass on static routes and VXLAN |
| 7 | Curriculum | Someone new can follow the guides from Milestone 0 to 6 alone |

## Licence

[Apache-2.0](LICENSE)
