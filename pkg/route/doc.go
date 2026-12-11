// Package route programs the routes that connect pods. The first routing
// module is static routes between nodes, one route per peer node's PodCIDR.
// A VXLAN module comes later (Milestone 6) behind the same interface.
//
// Nothing is implemented here yet: this module arrives in Milestone 4.
// Design note: docs/design/route.md
package route
