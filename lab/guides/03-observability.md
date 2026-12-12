# Guide 3: Watching OwlCNI work

**Goal:** follow one pod's `ADD` step by step, in a trace and in the event
log, then watch a step fail, and see what happens when the tracing itself
breaks.

**You need:** any lab; this guide installs what it needs.

Three records describe the same call, and one ID ties them together:

| Record | Where | Answers |
| --- | --- | --- |
| Call log | `/var/log/owlcni/calls.jsonl`, `make lab-calls` | What did the runtime ask, what did the plugin answer? |
| Trace | Jaeger | Which steps ran, in what order, how long did each take? |
| Event log | `/var/log/owlcni/events.jsonl`, `make lab-events` | What exactly did each step change? |

## Run it

```sh
make lab
make lab-observe    # OwlCNI, Jaeger and Prometheus; the agents learn Jaeger's address
make build
```

In another terminal, keep Jaeger's UI reachable:

```sh no-check
kubectl --context kind-owlcni -n owlcni-system port-forward deploy/jaeger 16686
```

Start a pod:

```sh
kubectl --context kind-owlcni run owl-a --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker","terminationGracePeriodSeconds":1}}' \
  -- sleep 3600
kubectl --context kind-owlcni wait --for=condition=Ready pod/owl-a --timeout=120s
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

**The events.** The same steps as text, with the state before and after:

```sh
bin/owlctl --context kind-owlcni events --pod default/owl-a --full
```

Read `before` and `after` of `iface.pod.up`: the interface goes from not up
to up. Read `ipam.allocate`: `leased` grows by one. (`make lab-events
NODE=owlcni-worker` prints the raw log of a node.)

**From a pod to its trace.** Kubernetes knows the ID too:

```sh
kubectl --context kind-owlcni describe pod owl-a | tail -3
```

The event `NetworkAttached` from `owlcni-agent` ends with the trace ID. Paste
it into Jaeger's search box. `make lab-calls NODE=owlcni-worker` shows the
same `trace_id` on the `ADD`. `STATUS` has none: the runtime polls it every
few seconds, so it is not traced.

Delete the pod and look at the `CNI DEL` trace: `iface.veth.delete`,
`iface.record.delete`, `ipam.release`.

```sh
kubectl --context kind-owlcni delete pod owl-a
```

**The numbers.** The agent counts what it does, and Prometheus collects it:

```sh no-check
kubectl --context kind-owlcni -n owlcni-system port-forward deploy/prometheus 9090
```

Open <http://localhost:9090> and try `owlcni_cni_calls_total`,
`owlcni_ipam_addresses_leased` or
`histogram_quantile(0.9, sum by (le, step) (rate(owlcni_step_duration_seconds_bucket[5m])))`.

## Break it and find out why

**Make a step fail.** OwlCNI has a switch for the lab: name a step, and it
fails on purpose.

```sh
make lab-install FAIL_STEP=iface.pod.route
kubectl --context kind-owlcni run owl-broken --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker","terminationGracePeriodSeconds":1}}' \
  -- sleep 3600
sleep 20
kubectl --context kind-owlcni get pod owl-broken
kubectl --context kind-owlcni describe pod owl-broken | tail -4
```

The pod stays in `ContainerCreating`. Two events tell why: the kubelet's
carries OwlCNI's message, and OwlCNI's own (`NetworkFailed`) adds the trace
ID. In Jaeger the `CNI ADD` trace is marked as failed:

- `iface.pod.route` is the red span; its error says that it failed on purpose.
- After it come the spans of the cleanup: `iface.veth.delete`,
  `iface.record.delete` and `ipam.release`. `iface.veth.delete` appears
  twice: the second one finds nothing left to delete.
- The runtime retries, so there is a new failed trace every few seconds.

The same story as text, and proof that each failed attempt cleaned up:

```sh
bin/owlctl --context kind-owlcni events --pod default/owl-broken --limit 12
bin/owlctl --context kind-owlcni leases --node owlcni-worker
```

No lease for `owl-broken`: a failed `ADD` leaves nothing behind. Switch the
fault off; the runtime's next retry succeeds without anybody touching the
pod:

```sh
make lab-install
kubectl --context kind-owlcni wait --for=condition=Ready pod/owl-broken --timeout=120s
kubectl --context kind-owlcni delete pod owl-broken
```

Try other steps: `ipam.allocate` fails before anything exists,
`iface.record.save` after everything does. The cleanup differs; the result
does not.

**Take Jaeger away.** Does a pod still get its network when the traces have
nowhere to go?

```sh
kubectl --context kind-owlcni -n owlcni-system scale deployment/jaeger --replicas=0
kubectl --context kind-owlcni run owl-dark --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker","terminationGracePeriodSeconds":1}}' \
  -- sleep 3600
kubectl --context kind-owlcni wait --for=condition=Ready pod/owl-dark --timeout=120s
bin/owlctl --context kind-owlcni events --pod default/owl-dark
```

It does, and as fast as before. The agent sends spans in the background, so
a collector that is down costs a call nothing, and the event log does not
depend on it. Only the trace of this pod is lost. The rule behind it:
observability must never be the reason a pod has no network.

```sh
kubectl --context kind-owlcni delete pod owl-dark
kubectl --context kind-owlcni -n owlcni-system scale deployment/jaeger --replicas=1
kubectl --context kind-owlcni -n owlcni-system rollout status deployment/jaeger --timeout=180s
```

Next: [guide 4](04-multi-node.md) crosses from one node to another.
