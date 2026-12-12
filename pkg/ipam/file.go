package ipam

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/kKEo/owlcni/pkg/observe"
)

// DefaultDir is where leases live on a node. One file per address, so that
// `ls` shows the pool and `cat` shows who holds an address.
const DefaultDir = "/var/lib/owlcni/ipam"

// lockName is the file every allocate and release locks first.
const lockName = ".lock"

// File is an Allocator that keeps each lease in its own JSON file,
// <dir>/<ip>.json.
type File struct {
	dir    string
	subnet *net.IPNet
	// now is replaced in tests.
	now func() time.Time

	// Recorder gets one step per allocate and release. Nil records nothing.
	Recorder *observe.Recorder
}

// Pool says how full the subnet is. It is the before and after state of the
// allocator's events.
type Pool struct {
	Leased   int `json:"leased"`
	Capacity int `json:"capacity"`
	// IP is the address the step handed out or freed, when there is one.
	IP string `json:"ip,omitempty"`
	// Reused is true when Allocate found that the attachment already had a
	// lease and returned it instead of taking a new address.
	Reused bool `json:"reused,omitempty"`
}

// NewFile returns an allocator for subnet that stores its leases in dir.
//
// Three addresses of the subnet are never handed out: the network address
// (the first), the gateway (the second, see Gateway) and the broadcast
// address (the last). A /24 therefore holds 253 pods.
func NewFile(dir string, subnet *net.IPNet) (*File, error) {
	if subnet == nil || subnet.IP.To4() == nil {
		return nil, fmt.Errorf("subnet %v is not IPv4: OwlCNI allocates IPv4 addresses only", subnet)
	}
	ones, bits := subnet.Mask.Size()
	if bits != 32 || ones > 30 {
		return nil, fmt.Errorf("subnet %v is too small: use a prefix of /30 or shorter", subnet)
	}
	network := subnet.IP.Mask(subnet.Mask).To4()
	return &File{
		dir:    dir,
		subnet: &net.IPNet{IP: network, Mask: subnet.Mask},
		now:    time.Now,
	}, nil
}

// Subnet returns the range this allocator serves.
func (f *File) Subnet() *net.IPNet { return f.subnet }

// Gateway returns the address reserved for the node's bridge: the first
// address after the network address (.1 in a /24).
func (f *File) Gateway() net.IP { return f.at(1) }

// Capacity is the number of addresses that can be leased.
func (f *File) Capacity() int { return int(f.size()) - 3 }

// size is the number of addresses in the subnet, usable or not.
func (f *File) size() uint32 {
	ones, bits := f.subnet.Mask.Size()
	return 1 << uint(bits-ones)
}

// at returns the address at offset i from the network address.
func (f *File) at(i uint32) net.IP {
	base := binary.BigEndian.Uint32(f.subnet.IP.To4())
	ip := make(net.IP, 4)
	binary.BigEndian.PutUint32(ip, base+i)
	return ip
}

// lock takes an exclusive lock on the lease directory and returns the
// function that drops it.
//
// The runtime may run the plugin for several pods at the same time (SPEC.md,
// Section 3, "Lifecycle & Ordering"). Without the lock, two processes could
// both see 10.244.1.5 as free and both hand it out.
func (f *File) lock() (unlock func(), err error) {
	if err := os.MkdirAll(f.dir, 0o755); err != nil {
		return nil, fmt.Errorf("create lease directory %s: %w", f.dir, err)
	}
	lf, err := os.OpenFile(filepath.Join(f.dir, lockName), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open lease lock: %w", err)
	}
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		_ = lf.Close()
		return nil, fmt.Errorf("lock lease directory %s: %w", f.dir, err)
	}
	return func() {
		_ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
		_ = lf.Close()
	}, nil
}

func (f *File) path(ip net.IP) string {
	return filepath.Join(f.dir, ip.String()+".json")
}

// read loads every lease file. The caller holds the lock.
func (f *File) read() ([]Lease, error) {
	entries, err := os.ReadDir(f.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read lease directory %s: %w", f.dir, err)
	}
	var leases []Lease
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(f.dir, e.Name())
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read lease %s: %w", p, err)
		}
		var l Lease
		if err := json.Unmarshal(data, &l); err != nil {
			return nil, fmt.Errorf("lease file %s is not valid JSON; delete it if its pod is gone: %w", p, err)
		}
		leases = append(leases, l)
	}
	sort.Slice(leases, func(i, j int) bool {
		return binary.BigEndian.Uint32(leases[i].IP.To4()) < binary.BigEndian.Uint32(leases[j].IP.To4())
	})
	return leases, nil
}

// Allocate implements Allocator. It hands out the lowest free address.
//
// Step: ipam.allocate, on the subnet. Before and after are the pool usage.
func (f *File) Allocate(ctx context.Context, containerID, ifName, pod string) (Lease, error) {
	unlock, err := f.lock()
	if err != nil {
		return Lease{}, err
	}
	defer unlock()

	leases, err := f.read()
	if err != nil {
		return Lease{}, err
	}
	before := Pool{Leased: len(leases), Capacity: f.Capacity()}

	// Decide first, write second. The decision reads only, so a dry run can
	// show which address the pod would get without taking it.
	after := before
	var lease Lease
	reused, exhausted := false, true
	taken := make(map[string]bool, len(leases))
	for _, l := range leases {
		if l.ContainerID == containerID && l.IfName == ifName {
			lease, reused, exhausted = l, true, false
			after.IP, after.Reused = l.IP.String(), true
		}
		taken[l.IP.String()] = true
	}
	// Offset 0 is the network address, 1 the gateway, size-1 the broadcast.
	for i := uint32(2); !reused && i < f.size()-1; i++ {
		if ip := f.at(i); !taken[ip.String()] {
			lease = Lease{IP: ip, ContainerID: containerID, IfName: ifName, Pod: pod, Time: f.now().UTC()}
			exhausted = false
			after.Leased++
			after.IP = ip.String()
			break
		}
	}
	full := fmt.Errorf("%w %s (%d of %d leased): delete pods on this node or give it a larger subnet",
		ErrExhausted, f.subnet, len(leases), f.Capacity())

	err = f.Recorder.StepPlanned(ctx, "ipam.allocate", f.subnet.String(), before, after, func(context.Context) (any, error) {
		switch {
		case exhausted:
			return before, full
		case reused:
			return after, nil
		}
		if err := f.write(lease); err != nil {
			return before, err
		}
		return after, nil
	})
	if err != nil {
		return Lease{}, err
	}
	if observe.Explaining(ctx) {
		if exhausted {
			return Lease{}, full
		}
		return lease, nil
	}
	f.Recorder.Metrics().SetPool(after.Leased, f.Capacity())
	return lease, nil
}

// write stores a lease. It writes a temporary file and renames it, so that a
// reader never sees half a lease.
func (f *File) write(l Lease) error {
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	tmp := f.path(l.IP) + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write lease: %w", err)
	}
	if err := os.Rename(tmp, f.path(l.IP)); err != nil {
		return fmt.Errorf("write lease: %w", err)
	}
	return nil
}

// Release implements Allocator.
//
// Step: ipam.release, on the attachment. Before and after are the pool usage.
func (f *File) Release(ctx context.Context, containerID, ifName string) error {
	unlock, err := f.lock()
	if err != nil {
		return err
	}
	defer unlock()

	leases, err := f.read()
	if err != nil {
		return err
	}
	before := Pool{Leased: len(leases), Capacity: f.Capacity()}
	planned := before
	for _, l := range leases {
		if l.ContainerID == containerID && l.IfName == ifName {
			planned.Leased--
			planned.IP = l.IP.String()
		}
	}
	after := before
	err = f.Recorder.StepPlanned(ctx, "ipam.release", containerID+"/"+ifName, before, planned, func(context.Context) (any, error) {
		for _, l := range leases {
			if l.ContainerID != containerID || l.IfName != ifName {
				continue
			}
			if err := os.Remove(f.path(l.IP)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return after, fmt.Errorf("remove lease %s: %w", f.path(l.IP), err)
			}
			after.Leased--
			after.IP = l.IP.String()
		}
		return after, nil
	})
	if !observe.Explaining(ctx) {
		f.Recorder.Metrics().SetPool(after.Leased, f.Capacity())
	}
	return err
}

// List implements Allocator.
func (f *File) List(_ context.Context) ([]Lease, error) {
	unlock, err := f.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	return f.read()
}
