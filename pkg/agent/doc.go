// Package agent is the wire between the plugin and the node agent.
//
// The runtime starts the plugin binary for every CNI call, and that process
// is gone a few milliseconds later. The agent is the long-running program on
// the node; it owns the state and does the work. The plugin hands each call
// over as one JSON request on a Unix socket and prints the agent's answer.
//
// The request carries exactly what the runtime gave the plugin (SPEC.md,
// Section 2): the verb, the CNI_* parameters and the config from stdin. The
// answer carries what the plugin must write to stdout, or the CNI error.
//
// Design note: docs/design/architecture.md
package agent
