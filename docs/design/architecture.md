# Architecture: plugin, agent, owlctl

**Status:** the plugin does single-node pod networking on its own and records every step (Milestone 3); agent and owlctl are design only.

OwlCNI has three programs.

- **`owlcni`, the plugin binary.** The container runtime (containerd in kind)
  runs it once per CNI call, with the verb in `CNI_COMMAND` and the network
  config on stdin. It stays thin: parse the request, start a trace, forward the
  request to the agent over a Unix socket, print the agent's answer. Until the
  agent exists (Milestone 4), the plugin does the work itself.
- **`owlcni-agent`, a DaemonSet.** Installs the plugin binary into
  `/opt/cni/bin` and the config into `/etc/cni/net.d`, reads the node's
  PodCIDR, owns node state (leases, interface records), programs routes to
  other nodes and exports traces, events and metrics.
- **`owlctl`, the inspection tool.** Reads lease files, interface records and
  live netlink state and explains a pod's network setup.

Why split plugin and agent: the plugin is a short-lived process, so anything
that must survive between calls (state, metrics, a trace exporter) lives in the
long-running agent, and a learner can watch one process.

Modules inside the agent (`ipam`, `iface`, `route`) sit behind small Go
interfaces and all report through `observe`.

## Open questions

- Socket path and wire format between plugin and agent (likely JSON over
  `/run/owlcni/agent.sock`), decided in Milestone 4.
