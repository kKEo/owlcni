package ipam

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/kKEo/owlcni/pkg/observe"
)

func newFile(t *testing.T, cidr string) *File {
	t.Helper()
	_, subnet, err := net.ParseCIDR(cidr)
	if err != nil {
		t.Fatal(err)
	}
	f, err := NewFile(filepath.Join(t.TempDir(), "ipam"), subnet)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestAllocateSkipsReservedAddresses(t *testing.T) {
	f := newFile(t, "10.244.1.0/24")
	ctx := context.Background()
	if got := f.Gateway().String(); got != "10.244.1.1" {
		t.Fatalf("gateway = %s, want 10.244.1.1", got)
	}
	l, err := f.Allocate(ctx, "c1", "eth0", "default/web-1")
	if err != nil {
		t.Fatal(err)
	}
	if l.IP.String() != "10.244.1.2" {
		t.Errorf("first lease = %s, want 10.244.1.2 (.0 and .1 are reserved)", l.IP)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "10.244.1.2.json")); err != nil {
		t.Errorf("lease file missing: %v", err)
	}
}

func TestAllocateIsIdempotentPerAttachment(t *testing.T) {
	f := newFile(t, "10.244.1.0/24")
	ctx := context.Background()
	a, _ := f.Allocate(ctx, "c1", "eth0", "")
	b, err := f.Allocate(ctx, "c1", "eth0", "")
	if err != nil || !a.IP.Equal(b.IP) {
		t.Fatalf("second allocate = %v, %v; want the same lease %v", b.IP, err, a.IP)
	}
	c, _ := f.Allocate(ctx, "c1", "net1", "")
	if c.IP.Equal(a.IP) {
		t.Fatalf("another interface of the same container got the same address %v", c.IP)
	}
}

func TestExhaustionAndReuse(t *testing.T) {
	// A /29 has 8 addresses: network, gateway, broadcast and 5 for pods.
	f := newFile(t, "10.0.0.0/29")
	ctx := context.Background()
	if f.Capacity() != 5 {
		t.Fatalf("capacity = %d, want 5", f.Capacity())
	}
	for i := 0; i < 5; i++ {
		if _, err := f.Allocate(ctx, string(rune('a'+i)), "eth0", ""); err != nil {
			t.Fatalf("allocate %d: %v", i, err)
		}
	}
	if _, err := f.Allocate(ctx, "one-too-many", "eth0", ""); !errors.Is(err, ErrExhausted) {
		t.Fatalf("err = %v, want ErrExhausted", err)
	}
	if err := f.Release(ctx, "b", "eth0"); err != nil {
		t.Fatal(err)
	}
	l, err := f.Allocate(ctx, "new", "eth0", "")
	if err != nil || l.IP.String() != "10.0.0.3" {
		t.Fatalf("after release: %v, %v; want the freed 10.0.0.3", l.IP, err)
	}
}

func TestReleaseTwiceSucceeds(t *testing.T) {
	f := newFile(t, "10.244.1.0/24")
	ctx := context.Background()
	if err := f.Release(ctx, "never-existed", "eth0"); err != nil {
		t.Fatalf("release of an unknown attachment: %v", err)
	}
	_, _ = f.Allocate(ctx, "c1", "eth0", "")
	for i := 0; i < 2; i++ {
		if err := f.Release(ctx, "c1", "eth0"); err != nil {
			t.Fatalf("release %d: %v", i, err)
		}
	}
	if leases, _ := f.List(ctx); len(leases) != 0 {
		t.Fatalf("leases left: %v", leases)
	}
}

// Several allocators on the same directory stand in for several plugin
// processes that the runtime started at the same time.
func TestConcurrentAllocatorsNeverShareAnAddress(t *testing.T) {
	_, subnet, _ := net.ParseCIDR("10.244.1.0/24")
	dir := filepath.Join(t.TempDir(), "ipam")
	const n = 60
	ips := make([]string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			f, err := NewFile(dir, subnet)
			if err != nil {
				t.Error(err)
				return
			}
			l, err := f.Allocate(context.Background(), "c"+string(rune('0'+i/10))+string(rune('0'+i%10)), "eth0", "")
			if err != nil {
				t.Error(err)
				return
			}
			ips[i] = l.IP.String()
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, ip := range ips {
		if seen[ip] {
			t.Fatalf("address %s was handed out twice", ip)
		}
		seen[ip] = true
	}
}

func TestAllocateAndReleaseAreRecordedAsSteps(t *testing.T) {
	ctx := context.Background()
	f := newFile(t, "10.244.1.0/29")
	sink := &observe.MemorySink{}
	rec, err := observe.New(ctx, observe.Config{Sink: sink})
	if err != nil {
		t.Fatal(err)
	}
	f.Recorder = rec

	if _, err := f.Allocate(ctx, "c1", "eth0", "default/web-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Allocate(ctx, "c1", "eth0", "default/web-1"); err != nil { // same attachment again
		t.Fatal(err)
	}
	if err := f.Release(ctx, "c1", "eth0"); err != nil {
		t.Fatal(err)
	}
	if err := f.Release(ctx, "c1", "eth0"); err != nil { // nothing left to release
		t.Fatal(err)
	}

	want := []struct {
		step          string
		before, after Pool
	}{
		{"ipam.allocate", Pool{Leased: 0, Capacity: 5}, Pool{Leased: 1, Capacity: 5, IP: "10.244.1.2"}},
		{"ipam.allocate", Pool{Leased: 1, Capacity: 5}, Pool{Leased: 1, Capacity: 5, IP: "10.244.1.2", Reused: true}},
		{"ipam.release", Pool{Leased: 1, Capacity: 5}, Pool{Leased: 0, Capacity: 5, IP: "10.244.1.2"}},
		{"ipam.release", Pool{Leased: 0, Capacity: 5}, Pool{Leased: 0, Capacity: 5}},
	}
	events := sink.Events()
	if len(events) != len(want) {
		t.Fatalf("%d events; want %d: %v", len(events), len(want), sink.Steps())
	}
	for i, w := range want {
		e := events[i]
		if e.Step != w.step || e.Before != w.before || e.After != w.after || e.Result != "ok" {
			t.Errorf("event %d = %s %+v -> %+v (%s); want %s %+v -> %+v", i, e.Step, e.Before, e.After, e.Result, w.step, w.before, w.after)
		}
	}
}

func TestNewFileRejectsUnusableSubnets(t *testing.T) {
	for _, cidr := range []string{"10.0.0.0/31", "fd00::/64"} {
		_, subnet, _ := net.ParseCIDR(cidr)
		if _, err := NewFile(t.TempDir(), subnet); err == nil {
			t.Errorf("NewFile(%s) succeeded, want an error", cidr)
		}
	}
}
