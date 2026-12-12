// Package cni holds the parts of OwlCNI that speak the CNI protocol:
// the spec versions we support, verb dispatch (ADD, DEL, CHECK, GC,
// STATUS, VERSION) and the types that travel between the kubelet's
// container runtime and the plugin binary.
//
// Spec: https://github.com/containernetworking/cni/blob/main/SPEC.md
//
// Milestone 4: the verbs live in Handler (verbs.go). The plugin (plugin.go)
// hands each call to the agent's socket when the config names one, and runs
// a Handler in its own process otherwise. ADD, DEL, CHECK and GC are one
// trace each; they use pkg/ipam for the address and pkg/iface for the bridge
// and the veth pair. Every call is recorded in the call log (calllog.go).
// Design note: docs/design/cni.md
package cni
