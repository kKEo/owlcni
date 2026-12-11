// Package iface creates the pod's network plumbing on the node: the Linux
// bridge, the veth pair, moving one end into the pod's network namespace and
// giving it an address. Every netlink change records its before and after state.
//
// Nothing is implemented here yet: this module arrives in Milestone 2.
// Design note: docs/design/iface.md
package iface
