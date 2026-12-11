package observe

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// DefaultEventLog is where events are written on a node.
const DefaultEventLog = "/var/log/owlcni/events.jsonl"

// EventLogEnv names the environment variable that overrides the event log
// path. It is mostly useful with cnitool and in tests.
const EventLogEnv = "OWLCNI_EVENT_LOG"

// Event is one line of the event log: one thing OwlCNI did to the node, or
// tried to do. The trace and span IDs are those of the step's span, so an
// event can be looked up in Jaeger and a span can be looked up here.
type Event struct {
	Time        string `json:"time"`
	TraceID     string `json:"trace_id"`
	SpanID      string `json:"span_id"`
	Verb        string `json:"verb"`
	Pod         string `json:"pod,omitempty"`
	ContainerID string `json:"container_id,omitempty"`
	Netns       string `json:"netns,omitempty"`
	// Step names what was done, for example "ipam.allocate".
	Step string `json:"step"`
	// Object names what it was done to, for example an address or an interface.
	Object string `json:"object"`
	// Before and After are the state of the object around the step. After a
	// failure, After holds whatever state the step could still report.
	Before any `json:"before"`
	After  any `json:"after"`
	// Result is "ok" or "error".
	Result     string  `json:"result"`
	Error      string  `json:"error,omitempty"`
	DurationMS float64 `json:"duration_ms"`
}

// Sink receives events. The file sink below is the one used on a node; tests
// collect events in memory.
type Sink interface {
	Write(Event) error
}

// FileSink appends events to a file, one JSON object per line.
type FileSink struct {
	Path string
}

// Write appends one event. O_APPEND keeps lines whole when several plugin
// processes write at the same time.
func (s FileSink) Write(e Event) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(s.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// MemorySink keeps events in memory, for tests.
type MemorySink struct {
	mu     sync.Mutex
	events []Event
}

// Write stores one event.
func (s *MemorySink) Write(e Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
	return nil
}

// Events returns a copy of what was written so far.
func (s *MemorySink) Events() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.events...)
}

// Steps returns the step names of the events, in order.
func (s *MemorySink) Steps() []string {
	var steps []string
	for _, e := range s.Events() {
		steps = append(steps, e.Step)
	}
	return steps
}
