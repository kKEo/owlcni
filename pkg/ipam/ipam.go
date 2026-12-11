package ipam

import (
	"context"
	"errors"
	"net"
	"time"
)

// Lease records that one address belongs to one attachment. The CNI spec
// identifies an attachment by the pair (container ID, interface name), so a
// lease does too (SPEC.md, Section 3).
type Lease struct {
	IP          net.IP    `json:"ip"`
	ContainerID string    `json:"container_id"`
	IfName      string    `json:"ifname"`
	Pod         string    `json:"pod,omitempty"` // "namespace/name", when the runtime told us
	Time        time.Time `json:"time"`
}

// Allocator hands out pod addresses.
//
// It is the seam a learner can replace: anything that implements these three
// methods can stand in for the file-backed allocator in file.go.
type Allocator interface {
	// Allocate returns an address for the attachment. Calling it again for
	// the same attachment returns the lease it already has.
	Allocate(ctx context.Context, containerID, ifName, pod string) (Lease, error)
	// Release frees the attachment's address. It succeeds when there is
	// nothing to free, because the runtime may send DEL more than once.
	Release(ctx context.Context, containerID, ifName string) error
	// List returns every lease, ordered by address. GC and owlctl use it.
	List(ctx context.Context) ([]Lease, error)
}

// ErrExhausted means every usable address of the subnet is leased.
var ErrExhausted = errors.New("no free address left in the subnet")
