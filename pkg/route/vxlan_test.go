package route

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kKEo/owlcni/pkg/observe"
)

// fakeVXLAN is a kernel in memory: a device and a table of peers.
type fakeVXLAN struct {
	dev    VXLANDeviceState
	table  map[string]VXLANPeer
	broken map[string]bool // pod ranges whose entries are incomplete
	fail   string          // set fails for this pod range
}

func (k *fakeVXLAN) device() *VXLANDeviceState { d := k.dev; return &d }

func (k *fakeVXLAN) want(cfg VXLANConfig) (*VXLANDeviceState, error) {
	vtep, err := VTEPAddress(cfg.PodCIDR)
	if err != nil {
		return nil, err
	}
	return &VXLANDeviceState{Name: VXLANDevice, Exists: true, Up: true, VNI: VNI, Port: VXLANPort, Local: cfg.NodeIP,
		Address: vtep.String() + "/32", MAC: VTEPMAC(vtep).String(), MTU: 1450}, nil
}

func (k *fakeVXLAN) ensure(cfg VXLANConfig) error {
	w, err := k.want(cfg)
	if err == nil {
		k.dev = *w
	}
	return err
}

func (k *fakeVXLAN) peers() ([]NodeRoute, error) {
	var out []NodeRoute
	for cidr, p := range k.table {
		r := NodeRoute{PodCIDR: cidr, Via: p.NodeIP}
		if k.broken[cidr] {
			r.Via = ""
		}
		out = append(out, r)
	}
	return out, nil
}

func (k *fakeVXLAN) set(p VXLANPeer) error {
	if p.PodCIDR == k.fail {
		return errors.New("operation not supported")
	}
	k.table[p.PodCIDR] = p
	delete(k.broken, p.PodCIDR)
	return nil
}

func (k *fakeVXLAN) remove(cidr string) error {
	delete(k.table, cidr)
	return nil
}

func newVXLAN(t *testing.T) (*VXLAN, *fakeVXLAN, *observe.MemorySink) {
	t.Helper()
	sink := &observe.MemorySink{}
	rec, err := observe.New(context.Background(), observe.Config{Sink: sink})
	if err != nil {
		t.Fatal(err)
	}
	k := &fakeVXLAN{dev: VXLANDeviceState{Name: VXLANDevice}, table: map[string]VXLANPeer{}, broken: map[string]bool{}}
	return &VXLAN{Recorder: rec, Config: VXLANConfig{NodeIP: "172.18.0.2", PodCIDR: "10.244.0.0/24"}, kernel: k}, k, sink
}

func TestVTEPIsDerivedFromThePodRange(t *testing.T) {
	vtep, err := VTEPAddress("10.244.2.0/24")
	if err != nil || vtep.String() != "10.244.2.0" {
		t.Fatalf("VTEPAddress = %v, %v", vtep, err)
	}
	if mac := VTEPMAC(vtep).String(); mac != "0a:59:0a:f4:02:00" {
		t.Errorf("VTEPMAC = %s", mac)
	}
	if _, err := VTEPAddress("fd00::/64"); err == nil {
		t.Error("an IPv6 range was accepted")
	}
	p, err := peerOf(NodeRoute{Node: "worker2", PodCIDR: "10.244.2.0/24", Via: "172.18.0.4"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Route != "10.244.2.0/24 via 10.244.2.0 dev owlvx0 onlink" ||
		p.Neigh != "10.244.2.0 lladdr 0a:59:0a:f4:02:00 dev owlvx0" ||
		p.FDB != "0a:59:0a:f4:02:00 dev owlvx0 dst 172.18.0.4" {
		t.Errorf("peer = %+v", p)
	}
}

func TestVXLANSync(t *testing.T) {
	v, k, sink := newVXLAN(t)
	ctx := context.Background()
	a := NodeRoute{Node: "worker", PodCIDR: "10.244.1.0/24", Via: "172.18.0.3"}
	b := NodeRoute{Node: "worker2", PodCIDR: "10.244.2.0/24", Via: "172.18.0.4"}

	// First sync: the device, then one step per peer, all in one trace.
	if err := v.Sync(ctx, []NodeRoute{b, a}); err != nil {
		t.Fatal(err)
	}
	if got := steps(sink); got != "vxlan.device.ensure owlvx0, vxlan.peer.add 10.244.1.0/24, vxlan.peer.add 10.244.2.0/24" {
		t.Errorf("first sync: %s", got)
	}
	events := sink.Events()
	if events[0].Verb != "ROUTES" || events[0].TraceID != events[2].TraceID {
		t.Errorf("the steps of one sync must share one ROUTES trace")
	}
	after, _ := events[1].After.(VXLANPeer)
	if after.FDB != "0a:59:0a:f4:01:00 dev owlvx0 dst 172.18.0.3" {
		t.Errorf("the event does not show the peer's entries: %+v", events[1].After)
	}
	if !k.dev.Up || k.dev.Address != "10.244.0.0/32" || k.dev.Local != "172.18.0.2" {
		t.Errorf("device = %+v", k.dev)
	}

	// Nothing differs: nothing is recorded.
	if err := v.Sync(ctx, []NodeRoute{a, b}); err != nil {
		t.Fatal(err)
	}
	if n := len(sink.Events()); n != 3 {
		t.Errorf("a sync without a difference recorded %d more events", n-3)
	}

	// worker2 moved to another address, worker left, and an entry of
	// worker3 was damaged by hand.
	c := NodeRoute{Node: "worker3", PodCIDR: "10.244.3.0/24", Via: "172.18.0.5"}
	if err := v.Sync(ctx, []NodeRoute{a, b, c}); err != nil {
		t.Fatal(err)
	}
	k.broken["10.244.3.0/24"] = true
	b.Via = "172.18.0.9"
	if err := v.Sync(ctx, []NodeRoute{b, c}); err != nil {
		t.Fatal(err)
	}
	if got := steps(sink); !strings.HasSuffix(got, "vxlan.peer.change 10.244.2.0/24, vxlan.peer.change 10.244.3.0/24, vxlan.peer.remove 10.244.1.0/24") {
		t.Errorf("last sync: %s", got)
	}
	if k.table["10.244.2.0/24"].NodeIP != "172.18.0.9" || len(k.table) != 2 {
		t.Errorf("table = %+v", k.table)
	}
	list, err := v.List(ctx)
	if err != nil || len(list) != 2 || list[0].Via != "172.18.0.9" {
		t.Errorf("List = %+v, %v", list, err)
	}
}

func TestVXLANSyncCarriesOnAfterAnError(t *testing.T) {
	v, k, sink := newVXLAN(t)
	k.fail = "10.244.1.0/24"
	err := v.Sync(context.Background(), []NodeRoute{
		{PodCIDR: "10.244.1.0/24", Via: "172.18.0.3"},
		{PodCIDR: "10.244.2.0/24", Via: "172.18.0.4"},
		{Node: "odd", PodCIDR: "10.244.9.0/24", Via: "not-an-address"},
	})
	if err == nil {
		t.Fatal("no error")
	}
	if got := steps(sink); got != "vxlan.device.ensure owlvx0, vxlan.peer.add 10.244.1.0/24!, vxlan.peer.add 10.244.2.0/24, vxlan.peer.add 10.244.9.0/24!" {
		t.Errorf("steps = %s", got)
	}
	if _, ok := k.table["10.244.2.0/24"]; !ok {
		t.Error("the good peer was not added")
	}
}
