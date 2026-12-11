// Package cni holds the parts of OwlCNI that speak the CNI protocol:
// the spec versions we support, verb dispatch (ADD, DEL, CHECK, GC,
// STATUS, VERSION) and the types that travel between the kubelet's
// container runtime and the plugin binary.
//
// Spec: https://github.com/containernetworking/cni/blob/main/SPEC.md
//
// Milestone 2: ADD, DEL and CHECK are real (verbs.go). They use pkg/ipam for
// the address and pkg/iface for the bridge and the veth pair; GC does nothing
// until the agent arrives in Milestone 4. Every call is recorded in the call
// log (calllog.go). Design note: docs/design/cni.md
package cni
