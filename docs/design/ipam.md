# pkg/ipam: pod IP allocation

**Status:** design only. Built in Milestone 2.

Allocates one IPv4 address per pod. In Milestone 2 the range is static, set in
the CNI config. From Milestone 4 the agent reads the node's PodCIDR (a /24
slice of `10.244.0.0/16` in the lab, from `Node.spec.podCIDR`) and passes it in.

## Interface (draft)

```go
type Allocator interface {
    Allocate(ctx context.Context, containerID, ifName string) (Lease, error)
    Release(ctx context.Context, containerID, ifName string) error
    List(ctx context.Context) ([]Lease, error) // used by GC and owlctl
}
```

## Transparency

- One JSON file per lease under `/var/lib/owlcni/ipam/<ip>.json`, holding the
  container ID, interface, pod name and time. A learner can `ls` and `cat` it.
- Every allocate and release is an event with the pool usage before and after.

## Decisions

- Own allocator instead of delegating to `host-local`: writing it is the lesson.
- First, gateway (`.1`) and broadcast addresses are reserved.
