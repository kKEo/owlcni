package cni

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/kKEo/owlcni/pkg/agent"
	"github.com/kKEo/owlcni/pkg/iface"
	"github.com/kKEo/owlcni/pkg/observe"
)

// fakePlumber stands in for the kernel: it remembers attachments in a map, so
// the verb logic can be tested on any system and without root. The tests that
// use the real one are in netns_test.go.
type fakePlumber struct {
	attached  map[string]*iface.Attachment
	attachErr error // returned by the next Attach
	tamper    func(*iface.State)
}

func (f *fakePlumber) Attach(ctx context.Context, req iface.Request) (*iface.Attachment, error) {
	if f.attachErr != nil {
		return nil, f.attachErr
	}
	key := iface.HostVethName(req.ContainerID, req.IfName)
	if _, ok := f.attached[key]; ok {
		return nil, iface.ErrExists
	}
	a := &iface.Attachment{
		ContainerID: req.ContainerID,
		IfName:      req.IfName,
		Netns:       req.Netns,
		Bridge:      iface.Link{Name: req.Bridge, MAC: "0a:58:0a:f4:01:01"},
		Host:        iface.Link{Name: key, MAC: "02:00:00:00:00:01"},
		Pod:         iface.Link{Name: req.IfName, MAC: "02:00:00:00:00:02", Sandbox: req.Netns},
		Address:     req.Address.String(),
		Gateway:     req.Gateway.String(),
	}
	if !observe.Explaining(ctx) {
		f.attached[key] = a
	}
	return a, nil
}

func (f *fakePlumber) Detach(ctx context.Context, containerID, ifName string) error {
	if observe.Explaining(ctx) {
		return nil
	}
	delete(f.attached, iface.HostVethName(containerID, ifName))
	return nil
}

func (f *fakePlumber) Inspect(_ context.Context, containerID, ifName, _ string) (*iface.State, error) {
	a, ok := f.attached[iface.HostVethName(containerID, ifName)]
	st := &iface.State{NetnsExists: true}
	if ok {
		*st = iface.State{
			HostVeth: a.Host.Name, HostExists: true, HostUp: true, HostMaster: a.Bridge.Name,
			NetnsExists: true, PodExists: true, PodUp: true, PodMAC: a.Pod.MAC,
			PodAddresses: []string{a.Address}, DefaultGateway: a.Gateway,
		}
	}
	if f.tamper != nil {
		f.tamper(st)
	}
	return st, nil
}

func (f *fakePlumber) Attachments() ([]*iface.Attachment, error) {
	var out []*iface.Attachment
	for _, a := range f.attached {
		out = append(out, a)
	}
	return out, nil
}

func (f *fakePlumber) Record(containerID, ifName string) (*iface.Attachment, error) {
	return f.attached[iface.HostVethName(containerID, ifName)], nil
}

// node is one pretend node: a data directory and a fake kernel.
type node struct {
	dir  string
	fake *fakePlumber
}

func newNode(t *testing.T) *node {
	t.Helper()
	n := &node{dir: t.TempDir(), fake: &fakePlumber{attached: map[string]*iface.Attachment{}}}
	orig := newPlumber
	newPlumber = func(string, *observe.Recorder) Plumber { return n.fake }
	t.Cleanup(func() { newPlumber = orig })
	return n
}

// conf returns the node's network config; extra is spliced in as more keys.
func (n *node) conf(cniVersion, subnet, extra string) string {
	return `{"cniVersion":"` + cniVersion + `","name":"owlcni","type":"owlcni","subnet":"` + subnet +
		`","dataDir":"` + n.dir + `"` + extra + `}`
}

func (n *node) leases(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(n.dir, "ipam", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range files {
		files[i] = strings.TrimSuffix(filepath.Base(files[i]), ".json")
	}
	return files
}

type addResult struct {
	CNIVersion string `json:"cniVersion"`
	Interfaces []struct {
		Name    string `json:"name"`
		Mac     string `json:"mac"`
		Sandbox string `json:"sandbox"`
	} `json:"interfaces"`
	IPs []struct {
		Address   string `json:"address"`
		Gateway   string `json:"gateway"`
		Interface *int   `json:"interface"`
	} `json:"ips"`
	Routes []struct {
		Dst string `json:"dst"`
		GW  string `json:"gw"`
	} `json:"routes"`
}

func errorCode(t *testing.T, c call) float64 {
	t.Helper()
	if c.exit == 0 {
		t.Fatalf("exit = 0, want a failure; stdout = %s", c.stdout)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(c.stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, c.stdout)
	}
	code, _ := got["code"].(float64)
	return code
}

func TestAddAnswersWithTheRealAttachment(t *testing.T) {
	for _, v := range SupportedVersions {
		t.Run(v, func(t *testing.T) {
			n := newNode(t)
			c := runPlugin(t, "ADD", n.conf(v, "10.244.1.0/24", ""))
			if c.exit != 0 {
				t.Fatalf("exit = %d, stdout = %s", c.exit, c.stdout)
			}
			var got addResult
			if err := json.Unmarshal([]byte(c.stdout), &got); err != nil {
				t.Fatalf("stdout is not JSON: %v\n%s", err, c.stdout)
			}
			if got.CNIVersion != v {
				t.Errorf("cniVersion = %q, want %q (the result must echo the input)", got.CNIVersion, v)
			}
			if len(got.Interfaces) != 3 || got.Interfaces[0].Name != "owl0" ||
				got.Interfaces[1].Name != iface.HostVethName("abc123", "eth0") ||
				got.Interfaces[2].Name != "eth0" || got.Interfaces[2].Sandbox != "/var/run/netns/test" {
				t.Errorf("interfaces = %+v; want bridge, host veth, pod interface", got.Interfaces)
			}
			if got.Interfaces[0].Sandbox != "" || got.Interfaces[1].Sandbox != "" {
				t.Errorf("node interfaces must not carry a sandbox: %+v", got.Interfaces)
			}
			// .0 is the network and .1 the gateway, so the first pod gets .2.
			if len(got.IPs) != 1 || got.IPs[0].Address != "10.244.1.2/24" || got.IPs[0].Gateway != "10.244.1.1" ||
				got.IPs[0].Interface == nil || *got.IPs[0].Interface != 2 {
				t.Errorf("ips = %+v", got.IPs)
			}
			if len(got.Routes) != 1 || got.Routes[0].Dst != "0.0.0.0/0" || got.Routes[0].GW != "10.244.1.1" {
				t.Errorf("routes = %+v", got.Routes)
			}

			data, err := os.ReadFile(filepath.Join(n.dir, "ipam", "10.244.1.2.json"))
			if err != nil {
				t.Fatalf("no lease file: %v", err)
			}
			if !strings.Contains(string(data), `"default/web-1"`) || !strings.Contains(string(data), `"abc123"`) {
				t.Errorf("lease does not name the pod and the container: %s", data)
			}
		})
	}
}

func TestDelRemovesEverythingAndCanBeRepeated(t *testing.T) {
	n := newNode(t)
	cfg := n.conf("1.1.0", "10.244.1.0/24", "")
	if c := runPlugin(t, "ADD", cfg); c.exit != 0 {
		t.Fatalf("ADD: %s", c.stdout)
	}
	for i := 1; i <= 2; i++ {
		c := runPlugin(t, "DEL", cfg)
		if c.exit != 0 || strings.TrimSpace(c.stdout) != "" {
			t.Fatalf("DEL number %d: exit = %d, stdout = %q; want 0 and no output", i, c.exit, c.stdout)
		}
	}
	if l := n.leases(t); len(l) != 0 {
		t.Errorf("leases left after DEL: %v", l)
	}
	if len(n.fake.attached) != 0 {
		t.Errorf("attachments left after DEL: %v", n.fake.attached)
	}
}

func TestDelWithoutAdd(t *testing.T) {
	n := newNode(t)
	if c := runPlugin(t, "DEL", n.conf("1.1.0", "10.244.1.0/24", "")); c.exit != 0 {
		t.Fatalf("DEL for a pod that was never added failed: %s", c.stdout)
	}
}

func TestAddTwiceFailsAndKeepsTheFirst(t *testing.T) {
	n := newNode(t)
	cfg := n.conf("1.1.0", "10.244.1.0/24", "")
	if c := runPlugin(t, "ADD", cfg); c.exit != 0 {
		t.Fatalf("ADD: %s", c.stdout)
	}
	if code := errorCode(t, runPlugin(t, "ADD", cfg)); code != float64(ErrInterfaceExists) {
		t.Errorf("second ADD: code = %v, want %d", code, ErrInterfaceExists)
	}
	if l := n.leases(t); len(l) != 1 || l[0] != "10.244.1.2" {
		t.Errorf("leases = %v; the first attachment must keep its address", l)
	}
	if len(n.fake.attached) != 1 {
		t.Errorf("attachments = %v; the first must stay", n.fake.attached)
	}
}

func TestAddRollsBackWhenPlumbingFails(t *testing.T) {
	n := newNode(t)
	n.fake.attachErr = errors.New("operation not permitted")
	c := runPlugin(t, "ADD", n.conf("1.1.0", "10.244.1.0/24", ""))
	if code := errorCode(t, c); code != float64(ErrPlumbing) {
		t.Errorf("code = %v, want %d", code, ErrPlumbing)
	}
	if !strings.Contains(c.stdout, "operation not permitted") {
		t.Errorf("the raw error is missing from the details: %s", c.stdout)
	}
	if l := n.leases(t); len(l) != 0 {
		t.Errorf("leases left after a failed ADD: %v", l)
	}
}

func TestAddWhenTheSubnetIsFull(t *testing.T) {
	n := newNode(t)
	// A /30 has four addresses: network, gateway, one pod, broadcast.
	cfg := n.conf("1.1.0", "10.244.1.0/30", "")
	if c := runPlugin(t, "ADD", cfg); c.exit != 0 {
		t.Fatalf("first ADD: %s", c.stdout)
	}
	c := runPluginAs(t, "second", "ADD", cfg)
	if code := errorCode(t, c); code != float64(ErrNoAddress) {
		t.Errorf("code = %v, want %d", code, ErrNoAddress)
	}
}

func TestSubnetIsRequired(t *testing.T) {
	newNode(t)
	for _, verb := range []string{"ADD", "DEL", "CHECK", "STATUS"} {
		t.Run(verb, func(t *testing.T) {
			c := runPlugin(t, verb, conf("1.1.0"))
			if code := errorCode(t, c); code != 7 {
				t.Errorf("code = %v, want 7", code)
			}
			if !strings.Contains(c.stdout, "subnet") {
				t.Errorf("the message does not say what to add: %s", c.stdout)
			}
		})
	}
	bad := `{"cniVersion":"1.1.0","name":"owlcni","type":"owlcni","subnet":"not-a-range"}`
	if code := errorCode(t, runPlugin(t, "STATUS", bad)); code != 7 {
		t.Errorf("unparsable subnet: code = %v, want 7", code)
	}
}

func TestGCRemovesWhatIsNotOnTheList(t *testing.T) {
	n := newNode(t)
	cfg := n.conf("1.1.0", "10.244.1.0/24", "")
	for _, id := range []string{"alive", "gone-1", "gone-2"} {
		if c := runPluginAs(t, id, "ADD", cfg); c.exit != 0 {
			t.Fatalf("ADD %s: %s", id, c.stdout)
		}
	}
	// A record without a lease: an ADD that died half-way.
	n.fake.attached[iface.HostVethName("orphan", "eth0")] = &iface.Attachment{ContainerID: "orphan", IfName: "eth0"}

	for _, key := range []string{"cni.dev/valid-attachments", "cni.dev/attachments"} {
		c := runPlugin(t, "GC", n.conf("1.1.0", "10.244.1.0/24", `,"`+key+`":[{"containerID":"alive","ifname":"eth0"}]`))
		if c.exit != 0 {
			t.Fatalf("GC: %s", c.stdout)
		}
		if l := n.leases(t); len(l) != 1 || l[0] != "10.244.1.2" {
			t.Errorf("leases after GC = %v; want only the one of the living pod", l)
		}
		if _, ok := n.fake.attached[iface.HostVethName("alive", "eth0")]; !ok || len(n.fake.attached) != 1 {
			t.Errorf("attachments after GC = %v; want only the living pod's", n.fake.attached)
		}
	}
}

func TestGCWithoutAListRemovesNothing(t *testing.T) {
	n := newNode(t)
	cfg := n.conf("1.1.0", "10.244.1.0/24", "")
	if c := runPlugin(t, "ADD", cfg); c.exit != 0 {
		t.Fatalf("ADD: %s", c.stdout)
	}
	if c := runPlugin(t, "GC", cfg); c.exit != 0 {
		t.Fatalf("GC: %s", c.stdout)
	}
	if l := n.leases(t); len(l) != 1 {
		t.Errorf("leases = %v; a GC request without the list must not touch them", l)
	}
	// An empty list is a list: no pod is alive.
	if c := runPlugin(t, "GC", n.conf("1.1.0", "10.244.1.0/24", `,"cni.dev/valid-attachments":[]`)); c.exit != 0 {
		t.Fatalf("GC: %s", c.stdout)
	}
	if l := n.leases(t); len(l) != 0 {
		t.Errorf("leases = %v; an empty list means that no pod is alive", l)
	}
}

// startAgent serves a Handler on a socket, like owlcni-agent does, and
// returns the config key that sends the plugin there.
func startAgent(t *testing.T, h *Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "owl")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "agent.sock")
	l, err := agent.Listen(socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- agent.Serve(ctx, l, h) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("the agent's server stopped with %v", err)
		}
		_ = os.RemoveAll(dir)
	})
	return `,"agentSocket":"` + socket + `"`
}

func TestThePluginHandsCallsToTheAgent(t *testing.T) {
	n := newNode(t)
	sink := &observe.MemorySink{}
	spans := tracetest.NewSpanRecorder()
	rec, err := observe.New(context.Background(), observe.Config{
		Sink: sink, Metrics: observe.NewMetrics(),
		TracerOptions: []sdktrace.TracerProviderOption{sdktrace.WithSpanProcessor(spans)},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := n.conf("1.0.0", "10.244.1.0/24", startAgent(t, &Handler{Recorder: rec}))

	add := runPlugin(t, "ADD", cfg)
	if add.exit != 0 {
		t.Fatalf("ADD: %s", add.stdout)
	}
	var got addResult
	if err := json.Unmarshal([]byte(add.stdout), &got); err != nil || got.CNIVersion != "1.0.0" || got.IPs[0].Address != "10.244.1.2/24" {
		t.Fatalf("result = %s (%v)", add.stdout, err)
	}
	// The agent recorded the steps, not the plugin: the plugin's own event
	// log stays empty and the agent's sink has them.
	if len(add.events) != 0 {
		t.Errorf("the plugin wrote %d events itself", len(add.events))
	}
	events := sink.Events()
	if len(events) != 1 || events[0].Step != "ipam.allocate" || events[0].Pod != "default/web-1" {
		t.Fatalf("agent events = %+v", events)
	}
	if add.record.TraceID == "" || add.record.TraceID != events[0].TraceID {
		t.Errorf("call log trace %q, agent trace %q: the plugin must log the agent's trace", add.record.TraceID, events[0].TraceID)
	}

	// A CNI error crosses the socket with its code and message.
	if code := errorCode(t, runPlugin(t, "ADD", cfg)); code != float64(ErrInterfaceExists) {
		t.Errorf("second ADD: code = %v, want %d", code, ErrInterfaceExists)
	}
	// The fault switch works per call, with one recorder for all calls.
	fail := runPluginAs(t, "other", "ADD", n.conf("1.1.0", "10.244.1.0/24", `,"failStep":"ipam.allocate"`+startAgent(t, &Handler{Recorder: rec})))
	if fail.exit == 0 || !strings.Contains(fail.stdout, "failStep") {
		t.Errorf("failStep through the agent: exit = %d, stdout = %s", fail.exit, fail.stdout)
	}
	if c := runPlugin(t, "DEL", cfg); c.exit != 0 {
		t.Fatalf("DEL: %s", c.stdout)
	}
	if l := n.leases(t); len(l) != 0 {
		t.Errorf("leases left: %v", l)
	}
}

func TestACallJoinsTheCallersTrace(t *testing.T) {
	n := newNode(t)
	sink := &observe.MemorySink{}
	rec, err := observe.New(context.Background(), observe.Config{Sink: sink})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(TraceparentEnv, "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01")
	c := runPlugin(t, "ADD", n.conf("1.1.0", "10.244.1.0/24", startAgent(t, &Handler{Recorder: rec})))
	if c.exit != 0 {
		t.Fatalf("ADD: %s", c.stdout)
	}
	if c.record.TraceID != "0af7651916cd43dd8448eb211c80319c" {
		t.Errorf("trace = %q, want the caller's", c.record.TraceID)
	}
}

func TestWithoutTheAgentTheNodeIsNotReady(t *testing.T) {
	newNode(t)
	missing := `,"agentSocket":"/tmp/owlcni-no-such-agent.sock"`
	cfg := `{"cniVersion":"1.1.0","name":"owlcni","type":"owlcni","subnet":"10.244.1.0/24"` + missing + `}`

	c := runPlugin(t, "STATUS", cfg)
	if code := errorCode(t, c); code != 50 {
		t.Errorf("STATUS: code = %v, want 50 (plugin not available)", code)
	}
	if !strings.Contains(c.stdout, "kubectl -n owlcni-system get pods") {
		t.Errorf("the message does not say what to check: %s", c.stdout)
	}
	if code := errorCode(t, runPlugin(t, "ADD", cfg)); code != 11 {
		t.Errorf("ADD: code = %v, want 11 (try again later)", code)
	}
}

func TestExplainChangesNothing(t *testing.T) {
	n := newNode(t)
	cfg := n.conf("1.1.0", "10.244.1.0/24", "")
	t.Setenv(ExplainEnv, "1")

	c := runPlugin(t, "ADD", cfg)
	if c.exit != 0 {
		t.Fatalf("ADD: %s", c.stdout)
	}
	// The answer names the address the pod would get...
	var got addResult
	if err := json.Unmarshal([]byte(c.stdout), &got); err != nil || len(got.IPs) != 1 || got.IPs[0].Address != "10.244.1.2/24" {
		t.Fatalf("result = %s (%v)", c.stdout, err)
	}
	// ...but nothing took it.
	if l := n.leases(t); len(l) != 0 {
		t.Errorf("a dry run left leases: %v", l)
	}
	if got := c.steps(); got != "ipam.allocate!" {
		t.Errorf("steps = %q", got)
	}
	e := c.events[0]
	if e.Result != observe.ResultDryRun {
		t.Errorf("result = %q, want %q", e.Result, observe.ResultDryRun)
	}
	after, _ := e.After.(map[string]any)
	if after["ip"] != "10.244.1.2" || after["leased"] != float64(1) {
		t.Errorf("the event does not show the plan: after = %v", e.After)
	}
	if !c.record.DryRun {
		t.Error("the call log does not mark the call as a dry run")
	}

	// A dry run of DEL leaves a real attachment alone.
	t.Setenv(ExplainEnv, "")
	if c := runPlugin(t, "ADD", cfg); c.exit != 0 {
		t.Fatalf("real ADD: %s", c.stdout)
	}
	t.Setenv(ExplainEnv, "1")
	if c := runPlugin(t, "DEL", cfg); c.exit != 0 || c.steps() != "ipam.release!" {
		t.Fatalf("dry DEL: exit %d, steps %q, %s", c.exit, c.steps(), c.stdout)
	}
	if l := n.leases(t); len(l) != 1 {
		t.Errorf("a dry run of DEL removed the lease: %v", l)
	}
}

func TestStatusAndGCSucceed(t *testing.T) {
	n := newNode(t)
	for _, verb := range []string{"STATUS", "GC"} {
		c := runPlugin(t, verb, n.conf("1.1.0", "10.244.1.0/24", ""))
		if c.exit != 0 || strings.TrimSpace(c.stdout) != "" {
			t.Errorf("%s: exit = %d, stdout = %q; want 0 and no output", verb, c.exit, c.stdout)
		}
	}
}

func TestCheck(t *testing.T) {
	n := newNode(t)
	cfg := n.conf("1.1.0", "10.244.1.0/24", "")
	add := runPlugin(t, "ADD", cfg)
	if add.exit != 0 {
		t.Fatalf("ADD: %s", add.stdout)
	}
	// The runtime sends the result of ADD back as prevResult.
	check := n.conf("1.1.0", "10.244.1.0/24", `,"prevResult":`+add.stdout)

	if c := runPlugin(t, "CHECK", check); c.exit != 0 || strings.TrimSpace(c.stdout) != "" {
		t.Fatalf("CHECK of a healthy pod: exit = %d, stdout = %s", c.exit, c.stdout)
	}

	t.Run("no prevResult", func(t *testing.T) {
		if code := errorCode(t, runPlugin(t, "CHECK", cfg)); code != 7 {
			t.Errorf("code = %v, want 7", code)
		}
	})
	t.Run("interface down", func(t *testing.T) {
		n.fake.tamper = func(s *iface.State) { s.PodUp = false }
		defer func() { n.fake.tamper = nil }()
		c := runPlugin(t, "CHECK", check)
		if code := errorCode(t, c); code != float64(ErrCheckFailed) {
			t.Errorf("code = %v, want %d", code, ErrCheckFailed)
		}
		if !strings.Contains(c.stdout, "is down") {
			t.Errorf("the details do not name the difference: %s", c.stdout)
		}
	})
	t.Run("lease deleted by hand", func(t *testing.T) {
		lease := filepath.Join(n.dir, "ipam", "10.244.1.2.json")
		saved, err := os.ReadFile(lease)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(lease); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.WriteFile(lease, saved, 0o644) }()
		if code := errorCode(t, runPlugin(t, "CHECK", check)); code != float64(ErrCheckFailed) {
			t.Errorf("code = %v, want %d", code, ErrCheckFailed)
		}
	})
	t.Run("another address in prevResult", func(t *testing.T) {
		other := strings.ReplaceAll(check, "10.244.1.2/24", "10.244.1.9/24")
		if code := errorCode(t, runPlugin(t, "CHECK", other)); code != float64(ErrCheckFailed) {
			t.Errorf("code = %v, want %d", code, ErrCheckFailed)
		}
	})
	t.Run("unknown container", func(t *testing.T) {
		if code := errorCode(t, runPluginAs(t, "stranger", "CHECK", check)); code != 3 {
			t.Errorf("code = %v, want 3", code)
		}
	})
}

func TestCallLogHoldsTheConversation(t *testing.T) {
	n := newNode(t)
	c := runPlugin(t, "ADD", n.conf("1.1.0", "10.244.1.0/24", ""))
	r := c.record
	if r.Verb != "ADD" || r.ExitCode != 0 {
		t.Errorf("verb = %q, exit_code = %d", r.Verb, r.ExitCode)
	}
	if r.Env["CNI_CONTAINERID"] != "abc123" || r.Env["CNI_IFNAME"] != "eth0" {
		t.Errorf("env = %v", r.Env)
	}
	if _, ok := r.Env[CallLogEnv]; ok {
		t.Errorf("env holds %s, want only CNI_* variables", CallLogEnv)
	}
	var in, out map[string]any
	if err := json.Unmarshal(r.Stdin, &in); err != nil || in["subnet"] != "10.244.1.0/24" {
		t.Errorf("stdin = %s (%v)", r.Stdin, err)
	}
	if err := json.Unmarshal(r.Stdout, &out); err != nil || out["cniVersion"] != "1.1.0" {
		t.Errorf("stdout = %s (%v)", r.Stdout, err)
	}
}

func TestEveryCallLeavesEventsOfOneTrace(t *testing.T) {
	n := newNode(t)
	cfg := n.conf("1.1.0", "10.244.1.0/24", "")

	// The fake plumber records no steps, so only the IPAM steps show here.
	// The full list, with the real plumber, is checked in netns_test.go.
	add := runPlugin(t, "ADD", cfg)
	if got := add.steps(); got != "ipam.allocate" {
		t.Errorf("ADD steps = %q", got)
	}
	e := add.events[0]
	if e.Verb != "ADD" || e.Pod != "default/web-1" || e.ContainerID != "abc123" || e.Object != "10.244.1.0/24" {
		t.Errorf("event = %+v", e)
	}
	if len(e.TraceID) != 32 || e.TraceID != add.record.TraceID {
		t.Errorf("event trace %q and call log trace %q must be the same 32 hex digits", e.TraceID, add.record.TraceID)
	}

	if got := runPlugin(t, "DEL", cfg).steps(); got != "ipam.release" {
		t.Errorf("DEL steps = %q", got)
	}
	if c := runPlugin(t, "STATUS", cfg); len(c.events) != 0 || c.record.TraceID != "" {
		t.Errorf("STATUS must not be traced: %d events, trace %q", len(c.events), c.record.TraceID)
	}
}

func TestFailedAddShowsItsRollbackInTheEvents(t *testing.T) {
	n := newNode(t)
	n.fake.attachErr = errors.New("operation not permitted")
	c := runPlugin(t, "ADD", n.conf("1.1.0", "10.244.1.0/24", ""))
	if got := c.steps(); got != "ipam.allocate ipam.release" {
		t.Errorf("steps = %q; want the allocation and then its rollback", got)
	}
}

func TestFailStep(t *testing.T) {
	n := newNode(t)
	c := runPlugin(t, "ADD", n.conf("1.1.0", "10.244.1.0/24", `,"failStep":"ipam.allocate"`))
	if c.exit == 0 {
		t.Fatalf("ADD succeeded although ipam.allocate was told to fail: %s", c.stdout)
	}
	if got := c.steps(); got != "ipam.allocate!" {
		t.Errorf("steps = %q", got)
	}
	if !strings.Contains(c.stdout, "failStep") {
		t.Errorf("the error does not say that the failure was asked for: %s", c.stdout)
	}
	if l := n.leases(t); len(l) != 0 {
		t.Errorf("leases left: %v", l)
	}
}

func TestSpansOfOneAdd(t *testing.T) {
	n := newNode(t)
	spans := tracetest.NewSpanRecorder()
	orig := newRecorder
	newRecorder = func(ctx context.Context, cfg observe.Config) (*observe.Recorder, error) {
		cfg.TracerOptions = append(cfg.TracerOptions, sdktrace.WithSpanProcessor(spans))
		return orig(ctx, cfg)
	}
	t.Cleanup(func() { newRecorder = orig })

	n.fake.attachErr = errors.New("operation not permitted")
	runPlugin(t, "ADD", n.conf("1.1.0", "10.244.1.0/24", ""))

	var names []string
	for _, s := range spans.Ended() {
		names = append(names, s.Name())
	}
	if got := strings.Join(names, ", "); got != "ipam.allocate, ipam.release, CNI ADD" {
		t.Fatalf("spans = %s", got)
	}
	root := spans.Ended()[2]
	if root.Status().Code != codes.Error {
		t.Errorf("the call failed but its span has status %v", root.Status().Code)
	}
	for _, a := range root.Attributes() {
		if a.Key == "k8s.pod" && a.Value.AsString() != "default/web-1" {
			t.Errorf("k8s.pod = %q", a.Value.AsString())
		}
	}
}

func TestPodName(t *testing.T) {
	tests := map[string]string{
		"K8S_POD_NAMESPACE=default;K8S_POD_NAME=web-1":              "default/web-1",
		"IgnoreUnknown=1;K8S_POD_NAME=web-1;K8S_POD_NAMESPACE=prod": "prod/web-1",
		"":                          "",
		"K8S_POD_NAMESPACE=default": "",
		"FOO=bar":                   "",
	}
	for in, want := range tests {
		if got := podName(in); got != want {
			t.Errorf("podName(%q) = %q, want %q", in, got, want)
		}
	}
}
