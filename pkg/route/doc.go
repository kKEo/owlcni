// Package route connects the pods of one node with the rest of the world:
// routes to the pod ranges of the other nodes, packet forwarding, and the
// address translation for traffic that leaves the pod network.
//
// The first routing module is static: one route per other node,
// "<its PodCIDR> via <its node IP>". A VXLAN module comes later (Milestone 6)
// behind the same Router interface.
//
// Design note: docs/design/route.md
package route
