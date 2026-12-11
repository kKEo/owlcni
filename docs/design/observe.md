# pkg/observe: traces, events, metrics

**Status:** design only. Built in Milestone 3. Every other module calls it.

| Layer | Answers | Output |
| --- | --- | --- |
| Traces | What happened, in what order, how long? | One OpenTelemetry trace per CNI call, a span per step |
| Events | What exactly changed on the node? | JSON lines in `/var/log/owlcni/events.jsonl` |
| Metrics | How is the network behaving over time? | Prometheus metrics from the agent |

## Event shape (draft)

```json
{"time": "...", "trace_id": "...", "span_id": "...", "verb": "ADD",
 "pod": "default/web-1", "netns": "/var/run/netns/cni-...", "step": "ipam.allocate",
 "object": "10.244.1.5", "before": null, "after": {...}, "result": "ok"}
```

## Rules

- No side effect without an event.
- A failed step closes its span with the error, the step and the partial state.
- Span export is asynchronous and never blocks the kubelet's call.
- `--explain` mode emits the events a step would produce and changes nothing.
