# Guide 3: Observability

**Goal:** follow one pod's `ADD` step by step, in a trace and in the event
log, and then watch a step fail.

Three records describe the same call, and one ID ties them together:

| Record | Where | Answers |
| --- | --- | --- |
| Call log | `/var/log/owlcni/calls.jsonl`, `make lab-calls` | What did the runtime ask, what did the plugin answer? |
| Trace | Jaeger | Which steps ran, in what order, how long did each take? |
| Event log | `/var/log/owlcni/events.jsonl`, `make lab-events` | What exactly did each step change? |

## Run it

```sh
make lab            # skip if the lab is up
make lab-observe    # starts Jaeger and Prometheus, restarts the agents with Jaeger's address
```

In another terminal, keep the UI reachable:

```sh
kubectl --context kind-owlcni -n owlcni-system port-forward deploy/jaeger 16686
```

Start a pod:

```sh
kubectl --context kind-owlcni run owl-a --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker","terminationGracePeriodSeconds":1}}' \
  -- sleep 3600
```

## What to look at

**The trace.** Open <http://localhost:16686>, choose the service `owlcni` and
find the trace `CNI ADD`. Its tags name the pod (`k8s.pod`), the container and
the network namespace. Under it, one span per step:

```
CNI ADD
  ipam.allocate          take the lowest free address
  iface.bridge.ensure    create owl0 if needed, gateway address, up
  iface.veth.create      the veth pair, one end inside the pod
  iface.veth.plug        host end into the bridge, up
  iface.pod.address      address on eth0
  iface.pod.up           eth0 up
  iface.pod.route        default route via the gateway
  iface.pod.announce     tell the neighbours which MAC has this address now
  iface.record.save      the attachment record
```

Each span has the tags `owlcni.object`, `owlcni.before` and `owlcni.after`.

**The events.**

```sh
make lab-events NODE=owlcni-worker
```

One line per step, with the same trace ID (shortened to 8 digits here). Read
`before` and `after` of `iface.pod.up`: the interface goes from not up to up.
Read `ipam.allocate`: `leased` goes from 0 to 1.

**From a call to its trace.** `make lab-calls NODE=owlcni-worker` shows
`trace_id` on every `ADD`, `DEL` and `CHECK`. Paste it into Jaeger's search
box. `STATUS` has none: the runtime polls it every few seconds, so it is not
traced.

Delete the pod and look at the `CNI DEL` trace: `iface.veth.delete`,
`iface.record.delete`, `ipam.release`.

## Watch a step fail

```sh
make lab-install FAIL_STEP=iface.pod.route
kubectl --context kind-owlcni run owl-broken --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker"}}' -- sleep 3600
kubectl --context kind-owlcni describe pod owl-broken | tail -5
```

The pod stays in `ContainerCreating`. Two events tell why: the kubelet's
carries OwlCNI's message, and OwlCNI's own (`NetworkFailed`) adds the trace
ID. In Jaeger the `CNI ADD` trace is marked as failed:

- `iface.pod.route` is the red span; its error says that it failed on purpose.
- After it come the spans of the cleanup: `iface.veth.delete`,
  `iface.record.delete` and `ipam.release`. `iface.veth.delete` appears
  twice: the second one finds nothing left to delete.
- The runtime retries, so there is a new failed trace every few seconds.

`make lab-state NODE=owlcni-worker` shows that nothing was left behind.

Switch the fault off and clean up:

```sh
make lab-install
kubectl --context kind-owlcni delete pod owl-broken
```

## Metrics

The agent counts what it does and serves the numbers on port 9477 of its
node; `make lab-observe` starts a Prometheus that collects them.

```sh
kubectl --context kind-owlcni -n owlcni-system port-forward deploy/prometheus 9090
```

Open <http://localhost:9090> and try `owlcni_cni_calls_total`,
`owlcni_ipam_addresses_leased` or
`histogram_quantile(0.9, sum by (le, step) (rate(owlcni_step_duration_seconds_bucket[5m])))`.

## Without Jaeger

Events are written with or without Jaeger. Traces are only sent when the
agent knows a collector; `make lab-install` tells it when the lab has a
Jaeger. The agent sends spans in the background, so a Jaeger that is down
never slows a pod's networking.

## Break it and find out why

Written in Milestone 7.
