package ctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/containernetworking/cni/pkg/types"

	"github.com/kKEo/owlcni/internal/api"
	"github.com/kKEo/owlcni/pkg/iface"
	"github.com/kKEo/owlcni/pkg/ipam"
	"github.com/kKEo/owlcni/pkg/observe"
	"github.com/kKEo/owlcni/pkg/route"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// fakeCluster answers from a map: "node path?query" -> the agent's answer.
type fakeCluster struct {
	pods    map[string]string // "namespace/name" -> node
	nodes   []string
	answers map[string]any
	asked   []string
}

func (f *fakeCluster) NodeOfPod(_ context.Context, namespace, name string) (string, error) {
	node, ok := f.pods[namespace+"/"+name]
	if !ok {
		return "", &AdviceError{Advice: "there is no pod " + name, Cause: ErrNotFound}
	}
	return node, nil
}

func (f *fakeCluster) Nodes(context.Context) ([]string, error) { return f.nodes, nil }

func (f *fakeCluster) Agent(_ context.Context, node, path string, query url.Values, into any) error {
	key := node + " " + path
	if len(query) > 0 {
		key += "?" + query.Encode()
	}
	f.asked = append(f.asked, key)
	answer, ok := f.answers[key]
	if !ok {
		return &AdviceError{Advice: "the OwlCNI agent on node " + node + " does not answer", Cause: errors.New("no route to host")}
	}
	// Through JSON, as over the wire.
	data, err := json.Marshal(answer)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, into)
}

var when = time.Date(2026, 12, 12, 9, 30, 0, 0, time.UTC)

func steps(result string) []observe.Event {
	return []observe.Event{
		{Time: "2026-12-12T09:30:00.001Z", TraceID: "0af7651916cd43dd8448eb211c80319c", Verb: "ADD", Pod: "shop/web-1", Step: "ipam.allocate", Object: "10.244.1.0/24",
			Before: ipam.Pool{Leased: 0, Capacity: 253}, After: ipam.Pool{Leased: 1, Capacity: 253, IP: "10.244.1.2"}, Result: result, DurationMS: 0.41},
		{Time: "2026-12-12T09:30:00.002Z", TraceID: "0af7651916cd43dd8448eb211c80319c", Verb: "ADD", Pod: "shop/web-1", Step: "iface.veth.create", Object: "owl1a2b3c4d5e6",
			Before: iface.LinkState{Name: "owl1a2b3c4d5e6"}, After: iface.LinkState{Name: "owl1a2b3c4d5e6", Exists: true, MTU: 1500}, Result: result, DurationMS: 3.2},
		{Time: "2026-12-12T09:30:00.006Z", TraceID: "0af7651916cd43dd8448eb211c80319c", Verb: "ADD", Pod: "shop/web-1", Step: "iface.pod.route", Object: "eth0",
			After: iface.LinkState{Name: "eth0", Exists: true, Up: true, Routes: []string{"default via 10.244.1.1"}}, Result: result, DurationMS: 0.3},
	}
}

func report() api.PodReport {
	return api.PodReport{
		Node: "owlcni-worker", Pod: "shop/web-1", PodCIDR: "10.244.1.0/24",
		Lease: &ipam.Lease{IP: net.ParseIP("10.244.1.2"), ContainerID: "8cad11049a8a7a878740b10bcdd6bb67", IfName: "eth0", Pod: "shop/web-1", Time: when},
		Attachment: &iface.Attachment{
			ContainerID: "8cad11049a8a7a878740b10bcdd6bb67", IfName: "eth0", Netns: "/var/run/netns/cni-04e258b9",
			Bridge: iface.Link{Name: "owl0", MAC: "0a:58:0a:f4:01:01"}, Host: iface.Link{Name: "owl1a2b3c4d5e6", MAC: "66:20:da:3a:36:cf"},
			Pod:     iface.Link{Name: "eth0", MAC: "16:b0:cc:ae:22:25", Sandbox: "/var/run/netns/cni-04e258b9"},
			Address: "10.244.1.2/24", Gateway: "10.244.1.1", MTU: 1500, Time: when,
		},
		Live: &iface.State{
			HostVeth: "owl1a2b3c4d5e6", HostExists: true, HostUp: true, HostMaster: "owl0",
			NetnsExists: true, PodExists: true, PodUp: true, PodMAC: "16:b0:cc:ae:22:25",
			PodAddresses: []string{"10.244.1.2/24"}, DefaultGateway: "10.244.1.1",
		},
		Differences: []string{},
		Routes: api.Routes{
			Module: "static",
			Wanted: []route.NodeRoute{
				{Node: "owlcni-control-plane", PodCIDR: "10.244.0.0/24", Via: "10.89.0.2"},
				{Node: "owlcni-worker2", PodCIDR: "10.244.2.0/24", Via: "10.89.0.3"},
			},
			Installed: []route.NodeRoute{{PodCIDR: "10.244.0.0/24", Via: "10.89.0.2"}, {PodCIDR: "10.244.2.0/24", Via: "10.89.0.3"}},
		},
		TraceID: "0af7651916cd43dd8448eb211c80319c",
		Steps:   steps("ok"),
	}
}

func brokenReport() api.PodReport {
	r := report()
	live := *r.Live
	live.DefaultGateway, live.HostMaster = "", ""
	r.Live = &live
	r.Differences = []string{
		"host interface owl1a2b3c4d5e6 is plugged into \"\", the record says owl0",
		"the pod's default route goes via \"\", the record says 10.244.1.1",
	}
	// One route is missing, one points at the wrong node, one is left over.
	r.Routes.Installed = []route.NodeRoute{{PodCIDR: "10.244.2.0/24", Via: "10.89.0.9"}, {PodCIDR: "10.244.7.0/24", Via: "10.89.0.7"}}
	r.Steps, r.TraceID = nil, ""
	r.Errors = []string{"event log: open /var/log/owlcni/events.jsonl: permission denied"}
	return r
}

func state(node, cidr string, leases []ipam.Lease, routes api.Routes) api.State {
	st := api.State{Node: node, Version: "test", PodCIDR: cidr, Bridge: "owl0", Leases: leases, Routes: routes}
	for _, l := range leases {
		st.Attachments = append(st.Attachments, &iface.Attachment{ContainerID: l.ContainerID, IfName: l.IfName, Host: iface.Link{Name: "owl" + l.ContainerID}})
	}
	return st
}

func cluster() *fakeCluster {
	worker := state("owlcni-worker", "10.244.1.0/24", []ipam.Lease{
		{IP: net.ParseIP("10.244.1.2"), ContainerID: "8cad11049a8a7a878740b10bcdd6bb67", IfName: "eth0", Pod: "shop/web-1", Time: when},
		{IP: net.ParseIP("10.244.1.3"), ContainerID: "c2", IfName: "eth0", Pod: "shop/web-2", Time: when.Add(time.Minute)},
	}, api.Routes{
		Module:    "static",
		Wanted:    []route.NodeRoute{{Node: "owlcni-worker2", PodCIDR: "10.244.2.0/24", Via: "10.89.0.3"}},
		Installed: []route.NodeRoute{{PodCIDR: "10.244.2.0/24", Via: "10.89.0.3"}},
	})
	// A lease whose interface record is gone.
	worker.Attachments = worker.Attachments[:1]
	worker2 := state("owlcni-worker2", "10.244.2.0/24", []ipam.Lease{
		{IP: net.ParseIP("10.244.2.2"), ContainerID: "c3", IfName: "eth0", Pod: "kube-system/coredns-559f6c778d-qzl9v", Time: when},
	}, api.Routes{
		Module: "vxlan",
		Wanted: []route.NodeRoute{{Node: "owlcni-worker", PodCIDR: "10.244.1.0/24", Via: "10.89.0.4"}},
	})
	later := steps("ok")[:1]
	later[0].Time, later[0].Pod, later[0].TraceID = "2026-12-12T09:30:00.004Z", "kube-system/coredns-559f6c778d-qzl9v", "b67ddeb49be91a49789062820931ca62"
	failed := steps("error")[2:]
	failed[0].Error = "step iface.pod.route failed on purpose"
	return &fakeCluster{
		pods:  map[string]string{"shop/web-1": "owlcni-worker", "shop/broken": "owlcni-worker"},
		nodes: []string{"owlcni-worker", "owlcni-worker2"},
		answers: map[string]any{
			"owlcni-worker pods/shop/web-1":  report(),
			"owlcni-worker pods/shop/broken": brokenReport(),
			"owlcni-worker state":            worker,
			"owlcni-worker2 state":           worker2,
			"owlcni-worker events":           api.Events{Node: "owlcni-worker", Events: append(steps("ok")[:2], failed...)},
			"owlcni-worker2 events":          api.Events{Node: "owlcni-worker2", Events: later},
			"owlcni-worker dry-run?pod=default%2Fdry-run": api.DryRun{
				Node: "owlcni-worker", Pod: "default/dry-run", Steps: steps(observe.ResultDryRun),
				Result: `{"cniVersion":"1.1.0","ips":[{"address":"10.244.1.2/24","gateway":"10.244.1.1","interface":2}]}`,
			},
			"owlcni-worker2 dry-run?pod=default%2Fdry-run": api.DryRun{
				Node: "owlcni-worker2", Pod: "default/dry-run", Steps: steps(observe.ResultDryRun)[:1],
				Error: types.NewError(100, "owlcni has no free pod address left in 10.244.2.0/30 on this node: delete pods you do not need", "no free address left in the subnet"),
			},
			"owlcni-worker events?limit=5&pod=shop%2Fweb-1&trace=abc&verb=ADD": api.Events{Node: "owlcni-worker", Events: []observe.Event{}},
		},
	}
}

func run(t *testing.T, c *fakeCluster, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Run(context.Background(), args, &out, &errOut, func(string, string) (Cluster, error) { return c, nil })
	return out.String(), errOut.String(), code
}

// TestGolden pins what people see. To accept a change on purpose:
// go test ./internal/ctl -update
func TestGolden(t *testing.T) {
	tests := []struct {
		name string
		args []string
		code int
	}{
		{"explain", []string{"explain", "pod/web-1", "-n", "shop"}, 0},
		{"explain-broken", []string{"explain", "-n", "shop", "pod/broken", "--jaeger-url", "http://jaeger.example/"}, 0},
		{"dry-run", []string{"explain", "--dry-run", "node/owlcni-worker"}, 0},
		{"dry-run-full", []string{"explain", "node/owlcni-worker2", "--dry-run"}, 0},
		{"leases", []string{"leases"}, 0},
		{"routes", []string{"routes"}, 3}, // worker2 lacks its route
		{"routes-one-node", []string{"routes", "--node", "owlcni-worker"}, 0},
		{"events", []string{"events"}, 0},
		{"events-full", []string{"events", "--node=owlcni-worker2", "--full"}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, errOut, code := run(t, cluster(), tt.args...)
			if code != tt.code || errOut != "" {
				t.Fatalf("exit %d (want %d), stderr %q", code, tt.code, errOut)
			}
			path := filepath.Join("testdata", tt.name+".golden")
			if *update {
				if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (create it with -update)", err)
			}
			if out != string(want) {
				t.Errorf("output differs from %s:\n%s\nwant:\n%s", path, out, want)
			}
		})
	}
}

func TestFlagsReachTheAgent(t *testing.T) {
	c := cluster()
	out, errOut, code := run(t, c, "events", "--node", "owlcni-worker", "--pod", "shop/web-1", "--trace", "abc", "--verb", "add", "--limit", "5")
	if code != 0 || !strings.Contains(out, "no events match") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if len(c.asked) != 1 || c.asked[0] != "owlcni-worker events?limit=5&pod=shop%2Fweb-1&trace=abc&verb=ADD" {
		t.Errorf("asked = %v", c.asked)
	}
}

func TestJSONOutput(t *testing.T) {
	out, _, code := run(t, cluster(), "explain", "pod/web-1", "-n", "shop", "-o", "json")
	var r api.PodReport
	if code != 0 || json.Unmarshal([]byte(out), &r) != nil || r.Pod != "shop/web-1" || len(r.Steps) != 3 {
		t.Errorf("exit %d, output %s", code, out)
	}
}

func TestMistakesSayWhatToDo(t *testing.T) {
	tests := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"no command", nil, 2, "Usage:"},
		{"unknown command", []string{"frobnicate"}, 2, `unknown command "frobnicate"`},
		{"explain without a target", []string{"explain"}, 2, "owlctl explain pod/NAME"},
		{"explain with a bare name", []string{"explain", "web-1"}, 2, "write `pod/NAME`"},
		{"dry run of a pod", []string{"explain", "--dry-run", "pod/web-1"}, 2, "node/NAME"},
		{"unknown flag", []string{"leases", "--nodes", "x"}, 2, "owlctl help"},
		{"bad output format", []string{"leases", "-o", "yaml"}, 2, "text or json"},
		{"stray argument", []string{"routes", "owlcni-worker"}, 2, "flags only"},
		{"unknown pod", []string{"explain", "pod/nope"}, 1, "there is no pod nope"},
		{"agent down", []string{"leases", "--node", "gone"}, 1, "does not answer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, errOut, code := run(t, cluster(), tt.args...)
			if code != tt.code || !strings.Contains(errOut, tt.want) {
				t.Errorf("exit %d (want %d), stderr %q (want it to contain %q), stdout %q", code, tt.code, errOut, tt.want, out)
			}
		})
	}
}

func TestAnErrorWithoutAdviceGetsAHint(t *testing.T) {
	var out, errOut bytes.Buffer
	code := Run(context.Background(), []string{"leases"}, &out, &errOut, func(string, string) (Cluster, error) {
		return nil, errors.New("boom")
	})
	if code != 1 || !strings.Contains(errOut.String(), "boom") || !strings.Contains(errOut.String(), "kubectl get nodes") {
		t.Errorf("exit %d, stderr %q", code, errOut.String())
	}
}

func TestHelp(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"--help"}, {"explain", "-h"}} {
		out, _, code := run(t, cluster(), args...)
		if code != 0 || !strings.Contains(out, "owlctl explain pod/NAME") {
			t.Errorf("%v: exit %d, %q", args, code, out)
		}
	}
}

// Flags may come before the command, as people know it from kubectl.
func TestFlagsBeforeTheCommand(t *testing.T) {
	out, errOut, code := run(t, cluster(), "--context", "kind-owlcni", "-n", "shop", "explain", "pod/web-1")
	if code != 0 || !strings.Contains(out, "Pod shop/web-1 on node owlcni-worker") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}
