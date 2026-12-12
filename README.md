# OwlCNI

OwlCNI is a Kubernetes CNI plugin built for learning. Every action it takes on
a node can be seen, traced back to the pod that caused it, and explained.
Clarity comes first; performance and feature breadth come second.

> **Status: Milestone 7, curriculum. All milestones are done.** Pods reach
> pods on any node over plain routes or a VXLAN tunnel, every step OwlCNI takes
> is a span in a trace and a line in an event log, `owlctl` explains a pod's
> network, and seven guides walk through all of it. Two optional parts were
> left out: network policy and an eBPF packet tracer. See the
> [milestones](#milestones).

## Prerequisites

- Go 1.26.8 or newer (the version in `go.mod`)
- [podman](https://podman.io/), [kind](https://kind.sigs.k8s.io/) and kubectl.
  podman runs the lab's nodes and the tests that need root on Linux, so both
  work from macOS too. On a Mac the lab uses the podman machine's rootful
  connection by itself; give the machine 4 GB of memory or more. Docker works
  as well: put `CONTAINER_TOOL=docker` in front of the `make` commands
- [golangci-lint](https://golangci-lint.run/) v2 for `make lint`
- [jq](https://jqlang.org/) for readable call logs and for two commands in the guides

## Quick start

The fastest way in is `make demo`: the whole story on a fresh lab, chapter by
chapter. To learn it properly, follow the [guides](lab/guides/README.md) from
guide 0.

```sh
make demo         # a fresh lab and the whole story, about five minutes
make build        # bin/owlcni, bin/owlcni-agent, bin/owlctl
make test         # unit tests, no root needed
make test-netns   # tests with real bridges and namespaces, in a privileged container
make test-cnitool # ADD, CHECK and DEL driven by cnitool, no Kubernetes involved
make lab          # 3-node kind cluster: 1 control plane, 2 workers, all NotReady
make lab-status   # nodes, their PodCIDRs, and the kubelet's reason for (Not)Ready
make lab-install  # build the agent's image and start the agent on every node: they turn Ready
make lab-install ROUTING=vxlan   # the same with a VXLAN tunnel between the nodes (default: static)
make lab-calls    # every CNI call the runtime made, as JSON
make lab-state    # each node's leases, attachment records, bridge and routes
make lab-observe  # start Jaeger and Prometheus in the lab and send the traces to Jaeger
make lab-events   # every step OwlCNI took, with the state before and after
make lab-logs     # what the agents logged
make test-e2e     # pods across nodes, Services, cleanup and traces, tested on the lab
bin/owlctl help   # explain a pod, list leases, routes and events, dry-run an ADD
make test-guides  # run the commands of every guide on a fresh lab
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
[lab/guides/00-foundations.md](lab/guides/00-foundations.md) walks through it.

## Lab: installing OwlCNI and reading the conversation

`make lab-install` builds the agent's image, loads it onto the nodes and
starts the agent as a DaemonSet ([`deploy/owlcni.yaml`](deploy/owlcni.yaml)).
On its node each agent copies the plugin to `/opt/cni/bin/owlcni` and, once it
can serve, writes `/etc/cni/net.d/10-owlcni.conflist` with the node's own
PodCIDR as `subnet`. The runtime now finds a CNI config, the plugin answers
`STATUS`, and the nodes turn `Ready`.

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

## Lab: pods on different nodes

Each agent watches the cluster's nodes and keeps one route per other node,
`<its PodCIDR> via <its address>`. It also switches packet forwarding on and
writes two NAT rules. With that, a pod reaches pods on other nodes, Services,
cluster DNS and addresses outside the cluster. When the agent on a node is
down, the plugin answers `STATUS` with "the agent is not running" and the
kubelet marks the node `NotReady` with that message; pods that run keep their
network. [lab/guides/04-multi-node.md](lab/guides/04-multi-node.md) walks
through it.

## Lab: watching OwlCNI work

`make lab-observe` starts Jaeger and Prometheus in the lab and tells the agent
on every node to send its traces to Jaeger. From then on each `ADD`, `DEL` and `CHECK` is one
trace with a span per step (`ipam.allocate`, `iface.veth.create`, ...), and
`make lab-events` prints the same steps with the state before and after.

To see a failure, break one step on purpose:

```sh
make lab-install FAIL_STEP=iface.pod.route   # every ADD now fails at that step
make lab-install                             # switch the fault off again
```

[lab/guides/03-observability.md](lab/guides/03-observability.md) walks through it.

## Lab: two ways across nodes

The agent runs one of two routing modules; both implement the same small Go
interface (`route.Router`).

| | `static` (default) | `vxlan` |
| --- | --- | --- |
| How a packet crosses | routed: the other node is the next hop | wrapped in UDP and sent to the other node |
| Per other node | 1 route | 1 route, 1 ARP entry, 1 FDB entry |
| Needs | all nodes on one L2 segment | any network that carries UDP between nodes |
| Pod MTU | the nodes' (1500) | 50 bytes less (1450) |

```sh
make lab-install ROUTING=vxlan    # switch the lab; ROUTING=static switches back
bin/owlctl routes                 # the MODULE column says what each node runs
make test-e2e ROUTING=vxlan       # the whole test suite on that module
```

[lab/guides/06-dataplanes.md](lab/guides/06-dataplanes.md) compares the two
side by side.

## Lab: asking owlctl

`owlctl` runs on your machine and reads the agents through the Kubernetes API
server, so it needs only a kubeconfig.

```sh
bin/owlctl explain pod/web-1                    # address, interfaces, routes, record against kernel, trace
bin/owlctl explain --dry-run node/owlcni-worker # what ADD would do for a new pod, nothing is changed
bin/owlctl leases                               # pod addresses in use, on every node
bin/owlctl routes                               # routes between nodes, wanted against installed
bin/owlctl events --pod default/web-1 --full    # the steps, with the state before and after
```

[lab/guides/05-owlctl.md](lab/guides/05-owlctl.md) walks through it.

## Documentation

- **[User guide](docs/guide/user/README.md)**: what OwlCNI is and how to see it work, for
  beginners. `make docs-site` builds it with its landing page and serves it locally;
  `.github/workflows/docs.yml` publishes the same site to GitHub Pages once Pages is
  switched on for the repository (Settings, Pages, Source: GitHub Actions).
- **[Lab guides](lab/guides/README.md)**: seven hands-on guides, each with things to break.
- **[Design notes](docs/design/README.md)**: one short note per module.

## Repository layout

```
cmd/owlcni/        plugin binary called by the runtime (thin: parse, forward, return)
cmd/owlcni-agent/  DaemonSet agent: installs binary and config, owns node state
internal/daemon/   the agent's parts: install, route controller, pod Events, state API
pkg/agent/         the wire between plugin and agent: JSON over a Unix socket
cmd/owlctl/        explain and inspect tool
internal/ctl/      owlctl's commands and output
internal/api/      what the agent answers on its HTTP port and owlctl reads
pkg/cni/           spec types, verb dispatch, version handling
pkg/ipam/          IPAM interface + file-backed allocator
pkg/iface/         veth, bridge and netns setup
pkg/route/         routes to other nodes (static or vxlan), forwarding, NAT rules
pkg/observe/       traces, events, metrics: shared by all modules
pkg/policy/        optional, not built
deploy/            DaemonSet, RBAC, CNI config, Jaeger and Prometheus manifests
lab/               kind config, scripts, the demo, guides per milestone
test/e2e/          tests that run against the lab cluster
docs/design/       one short design note per module
docs/guide/        the documentation site: landing page, logo and the user guide
```

Start with [docs/design/README.md](docs/design/README.md).

## Milestones

| # | Milestone | Done when |
| --- | --- | --- |
| 0 | Foundations | `make lab` brings up 3 NotReady nodes and this README explains why |
| 1 | Hello, CNI | A learner can read the exact runtime-to-plugin conversation for one pod |
| 2 | Single-node pod networking | Two pods on one node ping each other; deleting them frees IPs and interfaces |
| 3 | Observability core | Every pod has a trace with a span per step; failures show as failed spans |
| 4 | Agent and multi-node | Pods on different nodes talk; `STATUS` is not ready until the agent is up |
| 5 | owlctl and the packet path | `owlctl explain pod/web-1` prints the full story with trace links |
| 6 | Alternative dataplanes | The same tests pass on static routes and VXLAN |
| 7 | **Curriculum** (this tree) | Someone new can follow the guides from Milestone 0 to 6 alone |

## Licence

[Apache-2.0](LICENSE)
