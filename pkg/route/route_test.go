package route

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kKEo/owlcni/pkg/observe"
)

// fakeKernel is a routing table in a map.
type fakeKernel struct {
	routes map[string]NodeRoute
	fail   string // replace fails for this PodCIDR
}

func (k *fakeKernel) list() ([]NodeRoute, error) {
	var out []NodeRoute
	for _, r := range k.routes {
		out = append(out, NodeRoute{PodCIDR: r.PodCIDR, Via: r.Via})
	}
	return out, nil
}

func (k *fakeKernel) replace(r NodeRoute) error {
	if r.PodCIDR == k.fail {
		return errors.New("network is unreachable")
	}
	k.routes[r.PodCIDR] = r
	return nil
}

func (k *fakeKernel) remove(r NodeRoute) error {
	delete(k.routes, r.PodCIDR)
	return nil
}

func newStatic(t *testing.T) (*Static, *fakeKernel, *observe.MemorySink) {
	t.Helper()
	sink := &observe.MemorySink{}
	rec, err := observe.New(context.Background(), observe.Config{Sink: sink})
	if err != nil {
		t.Fatal(err)
	}
	k := &fakeKernel{routes: map[string]NodeRoute{}}
	return &Static{Recorder: rec, kernel: k}, k, sink
}

func steps(sink *observe.MemorySink) string {
	var out []string
	for _, e := range sink.Events() {
		s := e.Step + " " + e.Object
		if e.Result != "ok" {
			s += "!"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func TestSyncAppliesOnlyTheDifference(t *testing.T) {
	s, k, sink := newStatic(t)
	ctx := context.Background()
	a := NodeRoute{Node: "worker", PodCIDR: "10.244.1.0/24", Via: "172.18.0.3"}
	b := NodeRoute{Node: "worker2", PodCIDR: "10.244.2.0/24", Via: "172.18.0.4"}

	if err := s.Sync(ctx, []NodeRoute{b, a}); err != nil {
		t.Fatal(err)
	}
	if got := steps(sink); got != "route.add 10.244.1.0/24, route.add 10.244.2.0/24" {
		t.Errorf("first sync: %s", got)
	}
	if e := sink.Events()[0]; e.Verb != "ROUTES" || len(e.TraceID) != 32 || e.TraceID != sink.Events()[1].TraceID {
		t.Errorf("the changes of one sync must share one trace: %+v", sink.Events())
	}

	// Nothing changed: nothing is recorded.
	if err := s.Sync(ctx, []NodeRoute{a, b}); err != nil {
		t.Fatal(err)
	}
	if n := len(sink.Events()); n != 2 {
		t.Errorf("a sync without a difference recorded %d more events", n-2)
	}

	// worker2 got a new address, worker left, worker3 joined.
	b.Via = "172.18.0.9"
	c := NodeRoute{Node: "worker3", PodCIDR: "10.244.3.0/24", Via: "172.18.0.5"}
	if err := s.Sync(ctx, []NodeRoute{b, c}); err != nil {
		t.Fatal(err)
	}
	if got := steps(sink); !strings.HasSuffix(got, "route.add 10.244.3.0/24, route.change 10.244.2.0/24, route.remove 10.244.1.0/24") {
		t.Errorf("second sync: %s", got)
	}
	if len(k.routes) != 2 || k.routes["10.244.2.0/24"].Via != "172.18.0.9" {
		t.Errorf("kernel = %v", k.routes)
	}

	list, err := s.List(ctx)
	if err != nil || len(list) != 2 || list[0].PodCIDR != "10.244.2.0/24" {
		t.Errorf("List = %v, %v", list, err)
	}
}

func TestSyncCarriesOnAfterAnError(t *testing.T) {
	s, k, sink := newStatic(t)
	k.fail = "10.244.1.0/24"
	err := s.Sync(context.Background(), []NodeRoute{
		{PodCIDR: "10.244.1.0/24", Via: "172.18.0.3"},
		{PodCIDR: "10.244.2.0/24", Via: "172.18.0.4"},
	})
	if err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("err = %v", err)
	}
	if got := steps(sink); got != "route.add 10.244.1.0/24!, route.add 10.244.2.0/24" {
		t.Errorf("steps = %s", got)
	}
	if _, ok := k.routes["10.244.2.0/24"]; !ok {
		t.Error("the second route was not added after the first failed")
	}
}

func TestEnableForwarding(t *testing.T) {
	sink := &observe.MemorySink{}
	rec, _ := observe.New(context.Background(), observe.Config{Sink: sink})
	path := filepath.Join(t.TempDir(), "ip_forward")
	if err := os.WriteFile(path, []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n := &Node{Recorder: rec, ForwardingFile: path}
	for i := 0; i < 2; i++ {
		if err := n.EnableForwarding(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if data, _ := os.ReadFile(path); strings.TrimSpace(string(data)) != "1" {
		t.Errorf("file = %q", data)
	}
	events := sink.Events()
	if len(events) != 1 || events[0].Before != "0" || events[0].After != "1" {
		t.Errorf("events = %+v; want one step, from 0 to 1", events)
	}
}

func TestApplyNAT(t *testing.T) {
	sink := &observe.MemorySink{}
	rec, _ := observe.New(context.Background(), observe.Config{Sink: sink})
	table := ""
	var scripts []string
	n := &Node{Recorder: rec, nft: func(_ context.Context, stdin string, args ...string) (string, error) {
		if args[0] == "list" {
			if table == "" {
				return "", errors.New("No such file or directory")
			}
			// nft prints with its own indentation.
			return strings.ReplaceAll(table, "\t", "        "), nil
		}
		scripts = append(scripts, stdin)
		table = stdin[strings.Index(stdin, "table ip owlcni {"):]
		return "", nil
	}}
	nat := NAT{Bridge: "owl0", ClusterCIDR: "10.244.0.0/16"}
	for i := 0; i < 2; i++ {
		if err := n.ApplyNAT(context.Background(), nat); err != nil {
			t.Fatal(err)
		}
	}
	if len(scripts) != 1 {
		t.Fatalf("nft -f ran %d times; the second call must see that nothing differs", len(scripts))
	}
	for _, want := range []string{
		"delete table ip owlcni",
		`iifname "owl0" oifname "owl0" ct status dnat masquerade`,
		"ip saddr 10.244.0.0/16 ip daddr != 10.244.0.0/16 masquerade",
	} {
		if !strings.Contains(scripts[0], want) {
			t.Errorf("the script lacks %q:\n%s", want, scripts[0])
		}
	}
	if len(sink.Events()) != 1 || sink.Events()[0].Before != nil {
		t.Errorf("events = %+v", sink.Events())
	}

	// Another cluster range: the table is replaced, and the event shows the old one.
	nat.ClusterCIDR = "10.200.0.0/16"
	if err := n.ApplyNAT(context.Background(), nat); err != nil {
		t.Fatal(err)
	}
	if len(scripts) != 2 || sink.Events()[1].Before == nil {
		t.Errorf("a changed ruleset must be applied and show what was there before")
	}
}
