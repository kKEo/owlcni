// Package iface creates the pod's network plumbing on the node: the Linux
// bridge, the veth pair with one end inside the pod's network namespace, the
// pod's address and its default route.
//
// The types, the attachment records and Verify are plain Go and work
// everywhere. Plumber, which talks to the kernel over netlink, is Linux-only
// (plumber_linux.go); on other systems a stub returns ErrUnsupported so the
// project still builds. The tests that need root carry the build tag "netns"
// and run with `make test-netns`.
//
// Design note: docs/design/iface.md
package iface
