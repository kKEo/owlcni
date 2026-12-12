// Package api holds what the agent answers on its HTTP port and what owlctl
// reads there. Both sides use these types, so they cannot drift apart.
//
// Every endpoint is read-only:
//
//	GET /state                    the node: leases, attachment records, routes
//	GET /pods/<namespace>/<name>  one pod: lease, record, live state, the steps that built it
//	GET /events                   the event log, filtered with ?pod= ?trace= ?verb= ?limit=
//	GET /dry-run                  what ADD would do for a new pod on this node (?pod=namespace/name)
//
// owlctl reaches them through the API server, which can talk to any port of
// a node: /api/v1/nodes/<node>:9477/proxy/<path>.
package api

import (
	"github.com/containernetworking/cni/pkg/types"

	"github.com/kKEo/owlcni/pkg/iface"
	"github.com/kKEo/owlcni/pkg/ipam"
	"github.com/kKEo/owlcni/pkg/observe"
	"github.com/kKEo/owlcni/pkg/route"
)

// Port is where the agent serves, on its node's address.
const Port = 9477

// Routes are the routes to the other nodes' pods: Wanted from the cluster's
// node list, Installed from the kernel. They should match.
type Routes struct {
	// Module is the routing module the node runs: "static" or "vxlan".
	Module    string            `json:"module,omitempty"`
	Wanted    []route.NodeRoute `json:"wanted"`
	Installed []route.NodeRoute `json:"installed"`
}

// State is what the agent knows about its node (GET /state).
type State struct {
	Node    string `json:"node"`
	Version string `json:"version"`
	PodCIDR string `json:"pod_cidr"`
	Bridge  string `json:"bridge"`
	// Leases are the pod addresses in use, Attachments the interfaces built
	// for them. A pod has one of each.
	Leases      []ipam.Lease        `json:"leases"`
	Attachments []*iface.Attachment `json:"attachments"`
	Routes      Routes              `json:"routes"`
	// Errors lists what could not be read; the rest is still shown.
	Errors []string `json:"errors,omitempty"`
}

// PodReport is everything the agent knows about one pod's network
// (GET /pods/<namespace>/<name>).
type PodReport struct {
	Node    string `json:"node"`
	Pod     string `json:"pod"` // "namespace/name"
	PodCIDR string `json:"pod_cidr"`
	// Lease is the pod's address, Attachment what ADD recorded that it
	// built, Live what the kernel has right now.
	Lease      *ipam.Lease       `json:"lease"`
	Attachment *iface.Attachment `json:"attachment"`
	Live       *iface.State      `json:"live"`
	// Differences are the points where the record and the kernel disagree,
	// one sentence each. Empty means they agree.
	Differences []string `json:"differences"`
	Routes      Routes   `json:"routes"`
	// TraceID is the trace of the ADD that built the pod's network and
	// Steps its events, when the event log still has them.
	TraceID string          `json:"trace_id,omitempty"`
	Steps   []observe.Event `json:"steps"`
	Errors  []string        `json:"errors,omitempty"`
}

// Events is a part of a node's event log (GET /events).
type Events struct {
	Node   string          `json:"node"`
	Events []observe.Event `json:"events"`
}

// DryRun is what ADD would do for a new pod on the node (GET /dry-run).
// Nothing on the node was changed to find out.
type DryRun struct {
	Node string `json:"node"`
	Pod  string `json:"pod"`
	// Steps are the steps in order, each with the state now and the state
	// it would produce.
	Steps []observe.Event `json:"steps"`
	// Result is what the plugin would answer the runtime, or Error why it
	// would fail (for example: no free address).
	Result string       `json:"result,omitempty"`
	Error  *types.Error `json:"error,omitempty"`
}

// Problem is the body of an answer that is not 200.
type Problem struct {
	// Message says what is wrong and what to do.
	Message string `json:"message"`
}
