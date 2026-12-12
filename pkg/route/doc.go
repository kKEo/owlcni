// Package route connects the pods of one node with the rest of the world:
// routes to the pod ranges of the other nodes, packet forwarding, and the
// address translation for traffic that leaves the pod network.
//
// There are two routing modules behind the Router interface. Static: one
// route per other node, "<its PodCIDR> via <its node IP>". VXLAN: a tunnel
// interface, and per other node a route, an ARP entry and an FDB entry.
//
// Design note: docs/design/route.md
package route
