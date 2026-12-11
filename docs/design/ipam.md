# pkg/ipam: pod IP allocation

**Status:** built in Milestone 2 (`pkg/ipam/file.go`); steps and events since Milestone 3.

Allocates one IPv4 address per pod. In Milestone 2 the range is static, set in
the CNI config. From Milestone 4 the agent reads the node's PodCIDR (a /24
slice of `10.244.0.0/16` in the lab, from `Node.spec.podCIDR`) and passes it in.

## Interface

```go
type Allocator interface {
    Allocate(ctx context.Context, containerID, ifName, pod string) (Lease, error)
    Release(ctx context.Context, containerID, ifName string) error
    List(ctx context.Context) ([]Lease, error) // used by GC and owlctl
}
```

## Transparency

- One JSON file per lease under `/var/lib/owlcni/ipam/<ip>.json`, holding the
  container ID, interface, pod name and time. A learner can `ls` and `cat` it.
- Every allocate and release is a step (`ipam.allocate`, `ipam.release`) with
  the pool usage before and after. An allocate that finds an existing lease
  says `"reused": true`; a release with nothing to free still leaves an event.

## Decisions

- Own allocator instead of delegating to `host-local`: writing it is the lesson.
- Three addresses are never handed out: the network address (`.0`), the
  gateway (`.1`, the bridge's address) and the broadcast address. A /24 holds
  253 pods.
- The lowest free address is handed out, so the first pod on a node gets `.2`.
- The runtime may run calls for different pods in parallel, so every allocate
  and release takes a `flock` on `/var/lib/owlcni/ipam/.lock` first.
- `Allocate` for an attachment that already has a lease returns that lease;
  `Release` with nothing to release succeeds.
- In Milestones 2 and 3 the range is the `subnet` key of the CNI config;
  `make lab-install` writes each node's PodCIDR into it.
