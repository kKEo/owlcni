package observe

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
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

// ReadEvents returns the events in the log at path that keep accepts, oldest
// first. With limit > 0 only the newest limit of them are returned. A log
// that does not exist yet has no events. Lines that are not events (a line
// cut off by a full disk, say) are skipped.
func ReadEvents(path string, limit int, keep func(Event) bool) ([]Event, error) {
	f, err := os.Open(path) // #nosec G304 -- the event log's path is the agent's own setting
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var out []Event
	sc := bufio.NewScanner(f)
	// An event can carry a whole nftables table as its state.
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Step == "" {
			continue
		}
		if keep != nil && !keep(e) {
			continue
		}
		out = append(out, e)
		if limit > 0 && len(out) > 2*limit {
			out = append(out[:0], out[len(out)-limit:]...)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, sc.Err()
}
