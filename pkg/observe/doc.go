// Package observe is the transparency layer every other module calls:
// one OpenTelemetry trace per CNI call, one structured event per side effect
// (written to /var/log/owlcni/events.jsonl) and Prometheus metrics.
//
// Nothing is implemented here yet: this module arrives in Milestone 3.
// Design note: docs/design/observe.md
package observe
