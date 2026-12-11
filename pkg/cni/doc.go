// Package cni holds the parts of OwlCNI that speak the CNI protocol:
// the spec versions we support, verb dispatch (ADD, DEL, CHECK, GC,
// STATUS, VERSION) and the types that travel between the kubelet's
// container runtime and the plugin binary.
//
// Spec: https://github.com/containernetworking/cni/blob/main/SPEC.md
//
// Milestone 1: every verb is answered and every call is recorded in the call
// log (calllog.go). ADD returns a fixed result and creates no interface; real
// networking arrives in Milestone 2. Design note: docs/design/cni.md
package cni
