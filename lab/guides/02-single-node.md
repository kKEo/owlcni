# Guide 2: Pods on one node

**Goal:** see what `ADD` builds for a pod, reach one pod from another on the
same node, see `DEL` take everything away again, and find out what the lease
files are good for by deleting one.

**You need:** any lab; this guide installs OwlCNI if it is not there.

## The picture

```
        pod owl-a                 pod owl-b
   eth0 10.244.1.2/24        eth0 10.244.1.3/24
          |  veth pair              |  veth pair
   owl0603dadc5f3            owl67147e1f539        (node side)
          \_________ bridge owl0 ________/
                  10.244.1.1/24  = the pods' gateway
```

Your addresses and interface names will differ: which `10.244.x.0/24` a node
gets is decided when the cluster is created (`make lab-status` shows it).

## Run it

```sh
make lab
make lab-install
make build          # bin/owlctl, used further down
```

Start two pods on the same worker:

```sh
for n in a b; do
  kubectl --context kind-owlcni run owl-$n --image=busybox:1.36 \
    --overrides='{"spec":{"nodeName":"owlcni-worker","terminationGracePeriodSeconds":1}}' \
    -- sleep 3600
done
kubectl --context kind-owlcni wait --for=condition=Ready pod/owl-a pod/owl-b --timeout=120s
kubectl --context kind-owlcni get pods -o wide    # two different IPs from the node's range
```

Ping one from the other, and the gateway (the pod's default route names it):

```sh
B=$(kubectl --context kind-owlcni get pod owl-b -o jsonpath='{.status.podIP}')
GW=$(kubectl --context kind-owlcni exec owl-a -- ip route | awk '/^default/ {print $3}')
kubectl --context kind-owlcni exec owl-a -- ping -c 2 "$B"
kubectl --context kind-owlcni exec owl-a -- ping -c 1 "$GW"
```

## What to look at

```sh
make lab-state NODE=owlcni-worker
```

- **Leases:** one file per address in `/var/lib/owlcni/ipam`, named after the
  IP. Each holds the container ID, the interface and the pod's name. `.0` is
  the network and `.1` the gateway, so the first pod of a node gets `.2`.
- **Attachment records:** one file per pod in `/var/lib/owlcni/ifaces`, named
  after the node's end of the veth pair: what OwlCNI built, written down.

  ```sh
  ./lab/lab.sh exec owlcni-worker sh -c 'cat /var/lib/owlcni/ifaces/*.json'
  ```

- **The bridge:** `owl0` holds the gateway address, the `.1` of the node's
  range; under it, one `owl…`
  interface per pod.
- **Inside the pod:** `eth0` with the leased address and one route, the
  default route via the bridge.

  ```sh
  kubectl --context kind-owlcni exec owl-a -- ip addr show eth0
  kubectl --context kind-owlcni exec owl-a -- ip route
  ```

- **The `ADD` answer:** `make lab-calls NODE=owlcni-worker` shows three
  interfaces (bridge, host veth, `eth0` with its `sandbox`), the address with
  `"interface": 2` pointing at `eth0`, and the default route.

All of it for one pod, in one view:

```sh
bin/owlctl --context kind-owlcni explain pod/owl-a
```

## Without Kubernetes

`make test-cnitool` runs the same `ADD`, `CHECK` and `DEL` with `cnitool`, the
CNI project's small reference runtime, against a plain network namespace.
[`lab/cnitool.sh`](../cnitool.sh) is short enough to read from top to bottom.

## Break it and find out why

The lease files are the only memory of which address is taken. Delete the
lease of `owl-a` behind OwlCNI's back:

```sh
A=$(kubectl --context kind-owlcni get pod owl-a -o jsonpath='{.status.podIP}')
./lab/lab.sh exec owlcni-worker rm "/var/lib/owlcni/ipam/$A.json"
bin/owlctl --context kind-owlcni explain pod/owl-a || true
```

`owl-a` still runs and still answers pings, but OwlCNI no longer knows that
it has an address. So the next pod gets the lowest free one:

```sh
kubectl --context kind-owlcni run owl-c --image=busybox:1.36 \
  --overrides='{"spec":{"nodeName":"owlcni-worker","terminationGracePeriodSeconds":1}}' \
  -- sleep 3600
kubectl --context kind-owlcni wait --for=condition=Ready pod/owl-c --timeout=120s
kubectl --context kind-owlcni get pods -o wide
```

Two pods with one address. Traffic for it now reaches whichever pod
announced itself last. Nothing reports an error: Kubernetes trusts the
plugin's answer, and the plugin trusted its files. That is why the allocator
writes a lease before it hands out an address, takes a lock while it decides,
and why `owlctl leases` lists a record that has no lease:

```sh
bin/owlctl --context kind-owlcni leases --node owlcni-worker
```

## Clean up, and check that it is clean

```sh
kubectl --context kind-owlcni delete pod owl-c
kubectl --context kind-owlcni delete pod owl-a owl-b
make lab-state NODE=owlcni-worker
```

No lease, no record and no bridge port of the three pods is left. `DEL` for
`owl-a` found no lease to release and succeeded anyway: `DEL` must always be
safe to repeat. The bridge stays; the next pod uses it.

Next: [guide 3](03-observability.md) watches these steps happen.
