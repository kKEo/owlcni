// Package observe is the transparency layer every other module calls.
//
// A module wraps each change it makes to the node in Recorder.Step. One step
// then shows up in three places: as a span in the OpenTelemetry trace of the
// CNI call (trace.go), as a line in the event log with the state before and
// after (events.go), and in the metrics (metrics.go).
//
// A nil *Recorder records nothing, so modules work without any setup.
//
// Design note: docs/design/observe.md
package observe
