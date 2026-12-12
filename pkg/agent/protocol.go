package agent

import (
	"context"

	"github.com/containernetworking/cni/pkg/types"
)

// DefaultSocket is where the agent listens on a node.
const DefaultSocket = "/run/owlcni/agent.sock"

// Path is the one HTTP path the socket serves. The wire is HTTP only because
// that gives framing, status codes and a client for free; nothing of it
// leaves the node.
const Path = "/cni"

// Request is one CNI call, as the runtime made it.
type Request struct {
	// Verb is CNI_COMMAND: ADD, DEL, CHECK, GC or STATUS. The plugin answers
	// VERSION itself.
	Verb string `json:"verb"`
	// ContainerID, Netns, IfName, Args and Path are the CNI_* variables of
	// the same names.
	ContainerID string `json:"container_id,omitempty"`
	Netns       string `json:"netns,omitempty"`
	IfName      string `json:"ifname,omitempty"`
	Args        string `json:"args,omitempty"`
	Path        string `json:"path,omitempty"`
	// Stdin is the network config the runtime wrote to the plugin's stdin.
	Stdin string `json:"stdin"`
	// Traceparent is a W3C trace context header value. When the caller of
	// the plugin has a trace of its own (the TRACEPARENT environment
	// variable), the CNI call becomes a part of it; otherwise the agent
	// starts a new trace.
	Traceparent string `json:"traceparent,omitempty"`
	// Explain asks for a dry run: every step reports what it would change
	// and changes nothing. The answer has the same shape as a real one.
	Explain bool `json:"explain,omitempty"`
}

// Response is the answer to one Request.
type Response struct {
	// Stdout is what the plugin must print: the result of ADD, nothing for
	// the other verbs.
	Stdout string `json:"stdout,omitempty"`
	// Error is the CNI error of a failed call; the plugin prints it and
	// exits with 1.
	Error *types.Error `json:"error,omitempty"`
	// TraceID is the trace of the call, for the plugin's call log.
	TraceID string `json:"trace_id,omitempty"`
}

// Handler does the work of a CNI call. The verb logic in pkg/cni is one; the
// plugin without an agent calls it in its own process, the agent serves it
// on the socket.
type Handler interface {
	Handle(ctx context.Context, req Request) Response
}
