# Guide 2: Single-node pod networking

**Goal:** see what `ADD` builds for a pod, reach one pod from another on the
same node, and see `DEL` take everything away again.

## The picture

```
        pod owl-a                 pod owl-b
   eth0 10.244.1.2/24        eth0 10.244.1.3/24
          |  veth pair              |  veth pair
   owl0603dadc5f3            owl67147e1f539        (node side)
          \_________ bridge owl0 ________/
                  10.244.1.1/24  = the pods' gateway
```

## Run it

```sh
make lab            # skip if the lab is up
make lab-install
```

Start two pods on the same worker:

```sh
for n in a b; do
  kubectl --context kind-owlcni run owl-$n --image=busybox:1.36 \
    --overrides='{"spec":{"nodeName":"owlcni-worker","terminationGracePeriodSeconds":1}}' \
    -- sleep 3600
done
kubectl --context kind-owlcni get pods -o wide    # two different IPs from 10.244.1.0/24
```

Ping one from the other, and the gateway:

```sh
B=$(kubectl --context kind-owlcni get pod owl-b -o jsonpath='{.status.podIP}')
kubectl --context kind-owlcni exec owl-a -- ping -c 2 "$B"
kubectl --context kind-owlcni exec owl-a -- ping -c 1 10.244.1.1
```

## What to look at

```sh
make lab-state NODE=owlcni-worker
```

- **Leases:** one file per address in `/var/lib/owlcni/ipam`, named after the
  IP. Each holds the container ID, the interface and the pod's name. `.0` is
  the network and `.1` the gateway, so the first pod got `.2`.
- **Attachment records:** one file per pod in `/var/lib/owlcni/ifaces`, named
  after the node's end of the veth pair. Read one:
  `./lab/lab.sh exec owlcni-worker sh -c 'cat /var/lib/owlcni/ifaces/*.json'`.
- **The bridge:** `owl0` holds `10.244.1.1/24`; under it, one `owl…`
  interface per pod.
- **Inside the pod:** `kubectl --context kind-owlcni exec owl-a -- ip addr` and
  `... -- ip route`: `eth0` with the leased address and a default route via
  the bridge.
- **The `ADD` answer:** `make lab-calls NODE=owlcni-worker` now shows three
  interfaces (bridge, host veth, `eth0` with its `sandbox`), the address with
  `"interface": 2` pointing at `eth0`, and the default route.

## Clean up, and check that it is clean

```sh
kubectl --context kind-owlcni delete pod owl-a owl-b
make lab-state NODE=owlcni-worker    # no leases, no records, no ports on owl0
```

The bridge stays (it shows `DOWN` while it has no ports): the next pod uses it.

## Without Kubernetes

`make test-cnitool` runs the same `ADD`, `CHECK` and `DEL` with `cnitool`, the
CNI project's small reference runtime, against a plain network namespace.
[`lab/cnitool.sh`](../cnitool.sh) is short enough to read from top to bottom.

## What does not work yet

A pod on `owlcni-worker` cannot reach a pod on `owlcni-worker2`: neither node
knows a route to the other's pod range. Milestone 4 adds those routes.

## Break it and find out why

Written in Milestone 7.
