package iface

import (
	"net"
	"strings"
	"testing"
)

func TestHostVethName(t *testing.T) {
	a := HostVethName("0123456789abcdef0123456789abcdef", "eth0")
	if len(a) > 15 {
		t.Errorf("name %q is %d characters; Linux allows 15", a, len(a))
	}
	if !strings.HasPrefix(a, "owl") {
		t.Errorf("name %q does not start with owl", a)
	}
	if a != HostVethName("0123456789abcdef0123456789abcdef", "eth0") {
		t.Error("the same attachment gave two different names")
	}
	if a == HostVethName("0123456789abcdef0123456789abcdef", "net1") {
		t.Error("two interfaces of one container share a name")
	}
	if a == HostVethName("1123456789abcdef0123456789abcdef", "eth0") {
		t.Error("two containers share a name")
	}
}

func TestBridgeMAC(t *testing.T) {
	if got := BridgeMAC(net.ParseIP("10.244.1.1")).String(); got != "0a:58:0a:f4:01:01" {
		t.Errorf("BridgeMAC(10.244.1.1) = %s; want 0a:58:0a:f4:01:01", got)
	}
	if got := BridgeMAC(net.ParseIP("fd00::1")); got != nil {
		t.Errorf("BridgeMAC of an IPv6 address = %s; want none", got)
	}
}

func TestRecords(t *testing.T) {
	r := Records{Dir: t.TempDir() + "/ifaces"}

	if got, err := r.Load("c1", "eth0"); err != nil || got != nil {
		t.Fatalf("Load with no record = %v, %v; want nil, nil", got, err)
	}
	if err := r.Delete("c1", "eth0"); err != nil {
		t.Fatalf("Delete with no record: %v", err)
	}

	for _, id := range []string{"c1", "c2"} {
		a := &Attachment{ContainerID: id, IfName: "eth0", Host: Link{Name: HostVethName(id, "eth0")}, Address: "10.244.1.2/24"}
		if err := r.Save(a); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}
	got, err := r.Load("c1", "eth0")
	if err != nil || got == nil || got.ContainerID != "c1" || got.Address != "10.244.1.2/24" {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	list, err := r.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %d records, %v; want 2", len(list), err)
	}
	if err := r.Delete("c1", "eth0"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if list, _ := r.List(); len(list) != 1 || list[0].ContainerID != "c2" {
		t.Fatalf("after Delete, List = %+v", list)
	}
}

func TestVerify(t *testing.T) {
	rec := &Attachment{
		IfName:  "eth0",
		Netns:   "/var/run/netns/pod",
		Bridge:  Link{Name: "owl0"},
		Host:    Link{Name: "owlabc"},
		Pod:     Link{Name: "eth0", MAC: "aa:bb:cc:dd:ee:ff"},
		Address: "10.244.1.2/24",
		Gateway: "10.244.1.1",
	}
	good := State{
		HostExists: true, HostUp: true, HostMaster: "owl0",
		NetnsExists: true, PodExists: true, PodUp: true, PodMAC: "aa:bb:cc:dd:ee:ff",
		PodAddresses: []string{"10.244.1.2/24"}, DefaultGateway: "10.244.1.1",
	}
	if diffs := Verify(rec, &good); len(diffs) != 0 {
		t.Fatalf("healthy attachment reported: %v", diffs)
	}

	tests := []struct {
		name   string
		change func(*State)
		want   string
	}{
		{"host end deleted", func(s *State) { s.HostExists = false }, "owlabc is missing"},
		{"host end down", func(s *State) { s.HostUp = false }, "owlabc is down"},
		{"unplugged from the bridge", func(s *State) { s.HostMaster = "" }, "expected bridge owl0"},
		{"netns gone", func(s *State) { s.NetnsExists = false }, "is gone"},
		{"pod interface deleted", func(s *State) { s.PodExists = false }, "missing in the pod"},
		{"pod interface down", func(s *State) { s.PodUp = false }, "is down"},
		{"address removed", func(s *State) { s.PodAddresses = nil }, "expected 10.244.1.2/24"},
		{"default route removed", func(s *State) { s.DefaultGateway = "" }, "default route"},
		{"MAC changed", func(s *State) { s.PodMAC = "00:00:00:00:00:01" }, "expected aa:bb:cc:dd:ee:ff"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := good
			tt.change(&st)
			diffs := Verify(rec, &st)
			if len(diffs) != 1 || !strings.Contains(diffs[0], tt.want) {
				t.Errorf("Verify = %v; want one difference containing %q", diffs, tt.want)
			}
		})
	}
}
