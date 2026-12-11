# OwlCNI

OwlCNI is a Kubernetes CNI plugin built for learning. Every action it takes on
a node can be seen, traced back to the pod that caused it, and explained.
Clarity comes first; performance and feature breadth come second.

> **Status: Milestone 1, Hello, CNI.** The plugin answers every CNI verb and
> records each call, but there is no pod networking yet: `ADD` returns a fixed
> result. See the [milestones](#milestones).

## Prerequisites

- Go 1.26.8 or newer (the version in `go.mod`)
- Docker, [kind](https://kind.sigs.k8s.io/) and kubectl
- [golangci-lint](https://golangci-lint.run/) v2 for `make lint`

## Quick start

```sh
make build        # bin/owlcni, bin/owlcni-agent, bin/owlctl
make test         # unit tests, no root needed
make lab          # 3-node kind cluster: 1 control plane, 2 workers, all NotReady
make lab-status   # nodes, their PodCIDRs, and the kubelet's reason for (Not)Ready
make lab-install  # copy owlcni and its config onto the nodes: they turn Ready
make lab-calls    # every CNI call the runtime made, as JSON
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
docker exec owlcni-worker ls /etc/cni/net.d           # empty
kubectl --context kind-owlcni -n kube-system get pods  # coredns Pending
kubectl --context kind-owlcni describe node owlcni-worker | grep -A3 Taints
```

The nodes still get a PodCIDR (`10.244.x.0/24`) from the controller manager,
because the cluster has `podSubnet: 10.244.0.0/16`. OwlCNI's IPAM will use it.

## Lab: installing the plugin and reading the conversation

`make lab-install` copies the plugin to `/opt/cni/bin/owlcni` and
[`lab/10-owlcni.conflist`](lab/10-owlcni.conflist) to `/etc/cni/net.d` on every
node. The runtime now finds a CNI config, reports its network as ready, and
the nodes turn `Ready`.

Pods then start, but they are not connected to anything: in Milestone 1 `ADD`
creates no interface and always answers with the address `192.0.2.2`, so every
pod shows the same IP and CoreDNS never becomes ready. That is expected too.
What this milestone gives you is the conversation itself:

```sh
make lab-calls NODE=owlcni-worker
```

[lab/guides/01-hello-cni.md](lab/guides/01-hello-cni.md) walks through it.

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
| 1 | **Hello, CNI** (this tree) | A learner can read the exact runtime-to-plugin conversation for one pod |
| 2 | Single-node pod networking | Two pods on one node ping each other; deleting them frees IPs and interfaces |
| 3 | Observability core | Every pod has a trace with a span per step; failures show as failed spans |
| 4 | Agent and multi-node | Pods on different nodes talk; `STATUS` is not ready until the agent is up |
| 5 | owlctl and the packet path | `owlctl explain pod/web-1` prints the full story with trace links |
| 6 | Alternative dataplanes | The same tests pass on static routes and VXLAN |
| 7 | Curriculum | Someone new can follow the guides from Milestone 0 to 6 alone |

## Licence

[Apache-2.0](LICENSE)
