# pkg/observe: traces, events, metrics

**Status:** traces and events built in Milestone 3; background export, served metrics and Events on the Pod since Milestone 4. Every other module calls it.

| Layer | Answers | Output |
| --- | --- | --- |
| Traces | What happened, in what order, how long? | One OpenTelemetry trace per CNI call, a span per step |
| Events | What exactly changed on the node? | JSON lines in `/var/log/owlcni/events.jsonl` |
| Metrics | How is the network behaving over time? | Prometheus metrics from the agent |

## Event shape

```json
{"time": "...", "trace_id": "...", "span_id": "...", "verb": "ADD",
 "pod": "default/web-1", "container_id": "...", "netns": "/var/run/netns/cni-...",
 "step": "ipam.allocate", "object": "10.244.1.0/24",
 "before": {"leased": 0, "capacity": 253},
 "after": {"leased": 1, "capacity": 253, "ip": "10.244.1.2"},
 "result": "ok", "duration_ms": 0.39}
```

## Rules

- No side effect without an event.
- A failed step closes its span with the error, the step and the partial state.
- Span export is asynchronous and never blocks the kubelet's call.
- Explain mode (a dry run) emits the events a step would produce and changes nothing.

## As built (Milestone 3)

- `Recorder.Step(ctx, name, object, before, fn)` is the one entry point. `fn`
  returns the state after the step. One step gives one span, one event and
  one measurement. A nil `*Recorder` only runs `fn`, so modules need no setup
  in tests.
- `Recorder.StartCall` opens the root span `CNI <verb>`; the call's verb, pod,
  container and netns travel in the context, so one recorder can serve many
  calls (the agent, from Milestone 4).
- A failed step: span status `Error` with the error recorded on it, attributes
  `owlcni.step`, `owlcni.object`, `owlcni.before` and `owlcni.after` (the
  partial state), and an event with `"result": "error"`.
- Spans are always created, so events always carry IDs. They are exported
  over OTLP/HTTP only when `otlpEndpoint` is set.
- **Export is not asynchronous yet.** The plugin is a short process, so it
  sends its spans just before it exits and waits at most 500 ms
  (`FlushTimeout`), with no retry. A collector that is down costs each call up
  to that long. The agent takes over the export in Milestone 4.
- Measured cost with no collector: about 5 ms per `ADD` (12 ms instead of
  7 ms in `TestObservabilityOverhead`), most of it the extra kernel reads for
  the before and after state.
- `failStep: <step name>` makes that step fail without running. The error
  says that it was asked for.
- Metrics (`metrics.go`, own registry): `owlcni_cni_calls_total{verb,result}`,
  `owlcni_cni_call_duration_seconds{verb}`,
  `owlcni_step_duration_seconds{step}`, `owlcni_step_errors_total{step}`,
  `owlcni_ipam_addresses_leased`, `owlcni_ipam_addresses_capacity`. The plugin
  does not create them: a process that lives for one call has nobody to
  scrape it.
- The lab's Jaeger (`deploy/jaeger.yaml`) is one `hostNetwork` pod on the
  control-plane node, because pods cannot talk across nodes before
  Milestone 4. Its query API is `/api/v3/...` on port 16686.

## As built (Milestone 4)

- The agent has one `Recorder` for the life of the node. Its spans go out in
  the background (the SDK's batcher, 5 s per export), so a collector that is
  down no longer costs a call anything. The 500 ms flush remains only for a
  plugin that runs without an agent.
- `Recorder.StartTask(ctx, name)` opens a trace for work no CNI call asked
  for: `NODE SETUP` at agent start and `ROUTES` for each route sync that
  changes something. Their events carry that name where a call has its verb.
- `Call.FailStep` carries the fault switch per call.
- Metrics are served on `:9477/metrics` of every node and scraped by the
  lab's Prometheus (`deploy/prometheus.yaml`).
- Summary Events on the Pod: see docs/design/architecture.md.
- Jaeger stays a `hostNetwork` pod on the control-plane node, so traces work
  even when pod networking is what is broken.

## As built (Milestone 5): the dry run

- `observe.WithExplain(ctx)` marks a call as a dry run. `Step` then never
  calls its function. Because every change to a node happens inside a step,
  such a call cannot change anything: that is the whole safety argument, and
  it holds for modules written later too.
- `StepPlanned(ctx, name, object, before, planned, fn)` is `Step` for a step
  that can say beforehand what the object will look like. In a dry run the
  event carries `planned` as `after` and `"result": "dry-run"`. IPAM plans the
  address it would hand out; the plumber plans each interface state.
- Code between two steps asks `observe.Explaining(ctx)` where it needs
  something an earlier step would have created (the pod's namespace, a new
  link's MAC).
- A dry run is not counted in the metrics, and the fault switch does not fire
  in it. Its spans carry `owlcni.dry_run=true`.
- How to ask for one: `owlctl explain --dry-run node/NAME` (through the
  agent), or `OWLCNI_EXPLAIN=1` in the plugin's environment, for example with
  cnitool (`lab/cnitool.sh` shows it). The call log marks such a call with
  `"dry_run": true`. A pod "added" this way has no network, so a runtime must
  never set the variable.
