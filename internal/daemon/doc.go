// Package daemon is the owlcni-agent program: what runs on every node for as
// long as the node is up.
//
// It puts the plugin binary and its config onto the node, answers the
// plugin's CNI calls on a Unix socket, keeps the routes to the other nodes in
// step with the cluster, and serves metrics and a read-only view of the
// node's state.
//
// Design note: docs/design/architecture.md
package daemon
