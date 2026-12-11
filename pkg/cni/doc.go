// Package cni holds the parts of OwlCNI that speak the CNI protocol:
// the spec versions we support, verb dispatch (ADD, DEL, CHECK, GC,
// STATUS, VERSION) and the types that travel between the kubelet's
// container runtime and the plugin binary.
//
// Spec: https://github.com/containernetworking/cni/blob/main/SPEC.md
//
// Milestone 0 only records which spec versions OwlCNI targets.
// Verb handling arrives in Milestone 1. Design note: docs/design/cni.md
package cni
