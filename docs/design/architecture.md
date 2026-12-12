# Architecture: plugin, agent, owlctl

**Status:** plugin, agent and owlctl are built (Milestone 5).

OwlCNI has three programs.

- **`owlcni`, the plugin binary.** The container runtime (containerd in kind)
  runs it once per CNI call, with the verb in `CNI_COMMAND` and the network
  config on stdin. It stays thin: parse the request, start a trace, forward the
  request to the agent over a Unix socket, print the agent's answer. Without
  `agentSocket` in its config it does the work itself (cnitool, tests).
- **`owlcni-agent`, a DaemonSet.** Installs the plugin binary into
  `/opt/cni/bin` and the config into `/etc/cni/net.d`, reads the node's
  PodCIDR, owns node state (leases, interface records), programs routes to
  other nodes and exports traces, events and metrics.
- **`owlctl`, the inspection tool.** Asks the agents for leases, interface
  records, live kernel state and events, and explains a pod's network setup.

Why split plugin and agent: the plugin is a short-lived process, so anything
that must survive between calls (state, metrics, a trace exporter) lives in the
long-running agent, and a learner can watch one process.

Modules inside the agent (`ipam`, `iface`, `route`) sit behind small Go
interfaces and all report through `observe`.

## As built (Milestone 4)

**The wire** (`pkg/agent`). JSON over HTTP on the Unix socket
`/run/owlcni/agent.sock`, one `POST /cni` per call. The request is what the
runtime gave the plugin: verb, container ID, netns, interface name, `CNI_ARGS`,
`CNI_PATH` and stdin. The answer is what the plugin prints (`stdout`), or the
CNI `error`, plus the `trace_id`. HTTP gives framing and a client for free;
nothing leaves the node. The socket and its directory are for root only.

**Who starts the trace.** The agent, not the plugin: a process that lives for
one call cannot send spans in the background. The plugin gets the trace ID
back and writes it to the call log. When the plugin's caller has a trace of
its own (environment variable `TRACEPARENT`, a W3C value), the call joins it.

**The verb logic** stays in `pkg/cni` as `Handler`, not in `pkg/agent` as
first planned: `pkg/agent` is only the wire, so the plugin binary does not
link the Kubernetes client. The agent serves one `Handler` for all calls; the
plugin without an agent runs one for its single call.

**Agent start, in this order** (`internal/daemon/run.go`):

1. Read the node's `.spec.podCIDR` (waits up to two minutes for it).
2. Switch on `ip_forward` and write the NAT rules (trace `NODE SETUP`).
3. Copy the plugin binary into `/opt/cni/bin` (write, then rename).
4. Listen on the socket.
5. Watch the cluster's nodes and sync the routes (trace `ROUTES`).
6. Serve `/metrics`, `/healthz` and `/state` on port 9477.
7. Write the conflist. It comes last because the runtime reports the node's
   network as ready as soon as the file exists.

**When the agent stops** the conflist stays. The plugin then answers `STATUS`
with CNI error 50 and a message that says what to check, and the kubelet
shows that message on the `NotReady` node. `ADD`, `DEL` and `CHECK` get
error 11, "try again later". Running pods keep their network: interfaces and
routes are in the kernel, not in the agent.

**Events on the Pod.** After `ADD` the agent posts a Kubernetes Event on the
pod: `NetworkAttached` with address, interfaces and trace ID, or
`NetworkFailed` with OwlCNI's message. A failed `DEL` gives
`NetworkCleanupFailed`. Posting never delays or fails the call.

**The state API.** `GET /state` returns the node's leases, attachment records
and routes (wanted and installed) as JSON. It is read-only, and it is the
view `owlctl` will use, through the API server:
`kubectl get --raw /api/v1/nodes/<node>:9477/proxy/state`.

**Known limit: port 9477 has no authentication.** The agent uses the node's
network, so `/metrics` and `/state` answer anyone who can reach the node's
address, pods included. They show pod names, addresses and container IDs,
and change nothing. That is acceptable for a lab and not for a shared
cluster; there, bind the port to localhost (`OWLCNI_HTTP_ADDR`) or put an
authenticating proxy in front.

**Privileges.** The agent's container is privileged and uses the host
network: it creates interfaces, enters pods' network namespaces and writes
`/proc/sys` and nftables rules. Its ServiceAccount may read nodes and create
events, nothing else.

## As built (Milestone 5)

**owlctl runs on a laptop** and needs a kubeconfig, nothing else. It finds a
pod's node through the Kubernetes API and reads that node's agent through the
API server's node proxy, `/api/v1/nodes/<node>:9477/proxy/<path>`. Nobody has
to SSH or exec into a node. The user needs `get` on `nodes/proxy`.

**The agent's read-only API** (`internal/api` holds the types both sides use):

| Path | Answer |
| --- | --- |
| `GET /state` | the node: leases, attachment records, routes wanted and installed |
| `GET /pods/<namespace>/<name>` | one pod: lease, record, live kernel state, their differences, the steps of the `ADD` that built it |
| `GET /events?pod=&trace=&verb=&limit=` | the node's event log, filtered |
| `GET /dry-run?pod=<namespace>/<name>` | what `ADD` would do for a new pod, as steps |

**Commands** (`internal/ctl`): `explain pod/NAME`, `explain --dry-run
node/NAME`, `leases`, `routes`, `events`; `-o json` prints the agent's answer
unchanged. `routes` exits with 3 when a route is missing, wrong or left over,
so a script can test for it. Every error says what to do; a pod that uses the
node's network or is not scheduled gets its own sentence.

**"Recorded against live"** in `explain` is the same comparison `CHECK` makes
(`iface.Verify`), run by the agent at the moment of the question.

**The dry run** uses the real verb logic and the real modules with every
change skipped (see docs/design/observe.md). The agent runs it with a
recorder of its own, so a dry run adds nothing to the node's event log,
traces or metrics.

**Not built: the packet tracer.** The plan lists an eBPF tracer
(`owlctl trace-packet`) as the optional last step of this milestone. It is
left out; the packet path is described hop by hop in lab/guides/04 instead.

**Known limit.** The event log grows without bound and `explain` reads it
whole to find a pod's `ADD`. Fine for a lab; a long-lived node would need
rotation.

## As built (Milestone 6)

The agent builds one of two `route.Router` implementations at start, by
`OWLCNI_ROUTING` (docs/design/route.md). Everything else is the same for
both: the route controller, the state API (`routes.module` names the module)
and `owlctl`.
