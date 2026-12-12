# pkg/cni: spec, verbs and versions

**Status:** all verbs are real (Milestone 4): `ADD`, `DEL`, `CHECK` and `GC` are logged and traced, and `STATUS` depends on the agent.

OwlCNI targets [CNI spec 1.1.0](https://github.com/containernetworking/cni/blob/main/SPEC.md)
and also answers for 1.0.0. The verbs a 1.1.0 plugin handles:

| Verb | What the runtime asks | First milestone |
| --- | --- | --- |
| `VERSION` | Which spec versions do you support? | 1 |
| `ADD` | Connect this container's netns to the network | 1 (fixed result), 2 (real) |
| `DEL` | Undo ADD; must succeed even if things are already gone | 2 |
| `CHECK` | Is the container still set up as ADD left it? | 2 |
| `GC` | Clean up anything not in this list of valid attachments | 4 |
| `STATUS` | Is the plugin ready to accept ADD? | 2 (config is usable), 4 (agent is up) |

## Plan

- Use `github.com/containernetworking/cni/pkg/skel` for dispatch and
  `pkg/types/100` for results, so the code reads like the reference plugins.
- Milestone 1 logs every call (env vars, stdin, result) as JSON before any
  networking exists, so learners see the raw conversation first.

## As built (Milestone 1)

- Names: config file `10-owlcni.conflist`, network name `owlcni`, plugin
  `type: owlcni` (`pkg/cni/plugin.go`, `lab/10-owlcni.conflist`).
- `cni.Run` reads stdin, lets `skel.PluginMainFuncsWithError` work against
  pipes and then prints and logs what skel wrote. skel itself answers `VERSION`
  and rejects unknown spec versions (error code 1).
- Call log: one JSON line per call in `/var/log/owlcni/calls.jsonl`. The path
  comes from the `OWLCNI_CALL_LOG` environment variable, else the `logFile`
  config key, else the default. A log that cannot be written never fails the
  call.
- In Milestone 1 `ADD` returned a fixed result with the address
  `192.0.2.2/24` (a documentation range). Milestone 2 replaced it.
- Errors are CNI error JSON on stdout: code 6 for config that is not JSON,
  code 7 for a config that cannot be used.

## As built (Milestone 2)

The verb logic is in `pkg/cni/verbs.go`.

- Config keys of the `owlcni` entry: `subnet` (required: the node's pod range),
  `bridge` (default `owl0`), `mtu` (default 1500), `dataDir` (default
  `/var/lib/owlcni`) and `logFile`.
- `ADD`: lease an address (`pkg/ipam`), then attach the pod (`pkg/iface`). If
  attaching fails, the interface and the lease are removed again before the
  error is returned. The result lists three interfaces (bridge, host veth, pod
  interface with its `sandbox`), one address that points at the pod interface
  by index, and the default route.
- `ADD` for an interface name the pod already has fails with code 101 and
  leaves the existing attachment and its lease alone.
- `DEL`: detach, then release; both always run, and both succeed when there is
  nothing left to remove.
- `CHECK`: the lease, the attachment record, `prevResult` and the kernel's
  live state must agree. Every difference is listed in the error's `details`.
- `STATUS` fails with code 7 while `subnet` is missing or cannot be parsed, so
  the kubelet shows the reason on the node.
- OwlCNI's own error codes: 100 no free address, 101 interface exists,
  102 plumbing failed, 103 `CHECK` found differences.
- The verbs reach the kernel through the `Plumber` interface, so the unit
  tests run them against a fake on any system; `make test-netns` and
  `make test-cnitool` run them for real.

## As built (Milestone 3)

- `ADD`, `DEL` and `CHECK` start one trace each (`observed` in `verbs.go`).
  `STATUS` is not traced: the runtime polls it every few seconds.
- New config keys: `otlpEndpoint` (where traces go; empty means nowhere),
  `eventFile` and `failStep` (one step that fails on purpose).
- The call log line carries the `trace_id`, so a call leads to its events and
  to its trace in Jaeger.
- A recorder that cannot be set up, an event log that cannot be written and a
  collector that cannot be reached never fail the call; each prints what to do
  on stderr.

## As built (Milestone 4)

- The verbs are methods behind `Handler` (`verbs.go`), which takes an
  `agent.Request` and returns an `agent.Response`. `plugin.go` still lets the
  library's `skel` validate the call and answer `VERSION`; for the other verbs
  `dispatch` sends the request to the agent when the config has `agentSocket`
  and to a `Handler` in its own process otherwise.
- `STATUS` with an agent that does not answer: CNI error 50 ("plugin not
  available"). The other verbs: error 11 ("try again later"). Both messages
  name the socket and the `kubectl` commands to run.
- `GC` releases every lease and removes every interface whose attachment is
  not in `cni.dev/valid-attachments` (`cni.dev/attachments` is accepted too).
  It carries on after an error and reports all of them. A request without the
  list removes nothing; an empty list means that no pod is alive.
- `failStep` is read per call, so the agent's single recorder can serve calls
  with and without the fault.
- `Conflist` (`config.go`) builds the conflist the agent writes.
- The step list of `ADD` has one more entry, `iface.pod.announce`.

## As built (Milestone 5)

- `agent.Request` has `explain`; the plugin sets it from `OWLCNI_EXPLAIN`.
  The handler then runs the verb as a dry run and still answers in the
  normal shape: `ADD` returns the address and interface names the pod would
  get (without MACs, which only a real interface has).
- `Stdin` (`config.go`) builds the config the runtime would send for the
  network `Conflist` describes; the agent's dry run uses it.
