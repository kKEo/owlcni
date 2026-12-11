// Package ipam hands out pod IP addresses from the node's PodCIDR.
//
// OwlCNI keeps its own file-backed allocator instead of delegating to the
// host-local plugin, because writing it is the lesson. Every lease is a JSON
// file a learner can cat, and every allocation and release is an event.
//
// Nothing is implemented here yet: this module arrives in Milestone 2.
// Design note: docs/design/ipam.md
package ipam
