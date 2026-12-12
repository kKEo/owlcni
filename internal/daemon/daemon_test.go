package daemon

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cnitypes "github.com/containernetworking/cni/pkg/types"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/kKEo/owlcni/internal/api"
	"github.com/kKEo/owlcni/pkg/agent"
	"github.com/kKEo/owlcni/pkg/cni"
	"github.com/kKEo/owlcni/pkg/iface"
	"github.com/kKEo/owlcni/pkg/ipam"
	"github.com/kKEo/owlcni/pkg/observe"
	"github.com/kKEo/owlcni/pkg/route"
)

func node(name, cidr, ip string) *corev1.Node {
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.NodeSpec{PodCIDR: cidr}}
	if ip != "" {
		n.Status.Addresses = []corev1.NodeAddress{
			{Type: corev1.NodeHostName, Address: name},
			{Type: corev1.NodeInternalIP, Address: ip},
		}
	}
	return n
}

func TestDesiredRoutes(t *testing.T) {
	got := DesiredRoutes("worker", []*corev1.Node{
		node("worker2", "10.244.2.0/24", "172.18.0.4"),
		node("worker", "10.244.1.0/24", "172.18.0.3"), // this node: no route to itself
		node("control-plane", "10.244.0.0/24", "172.18.0.2"),
		node("joining", "", "172.18.0.5"),       // no pod range yet
		node("no-address", "10.244.9.0/24", ""), // no address yet
	})
	want := []route.NodeRoute{
		{Node: "control-plane", PodCIDR: "10.244.0.0/24", Via: "172.18.0.2"},
		{Node: "worker2", PodCIDR: "10.244.2.0/24", Via: "172.18.0.4"},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("routes = %+v\nwant     %+v", got, want)
	}
}

// fakeRouter records what Sync was asked for.
type fakeRouter struct{ synced chan []route.NodeRoute }

func (f *fakeRouter) Sync(_ context.Context, want []route.NodeRoute) error {
	f.synced <- want
	return nil
}
func (f *fakeRouter) List(context.Context) ([]route.NodeRoute, error) { return nil, nil }

func TestRoutesFollowTheClustersNodes(t *testing.T) {
	client := fake.NewClientset(
		node("worker", "10.244.1.0/24", "172.18.0.3"),
		node("worker2", "10.244.2.0/24", "172.18.0.4"),
	)
	router := &fakeRouter{synced: make(chan []route.NodeRoute, 10)}
	c, factory, err := newRouteController(client, "worker", router, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	factory.Start(ctx.Done())
	ready := make(chan error, 1)
	go c.run(ctx, time.Hour, ready)
	if err := <-ready; err != nil {
		t.Fatal(err)
	}

	next := func(what string, n int) []route.NodeRoute {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case r := <-router.synced:
				if len(r) == n {
					return r
				}
			case <-deadline:
				t.Fatalf("%s: no sync with %d route(s) arrived", what, n)
			}
		}
	}
	if r := next("start", 1); r[0].Node != "worker2" {
		t.Errorf("first sync = %+v", r)
	}
	// A node joins: the controller wakes up and wants a second route.
	if _, err := client.CoreV1().Nodes().Create(ctx, node("worker3", "10.244.3.0/24", "172.18.0.5"), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if r := next("node joined", 2); r[1].PodCIDR != "10.244.3.0/24" || r[1].Via != "172.18.0.5" {
		t.Errorf("after the join = %+v", r)
	}
	// It leaves again.
	if err := client.CoreV1().Nodes().Delete(ctx, "worker3", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	next("node left", 1)
}

type fixed struct{ resp agent.Response }

func (f fixed) Handle(context.Context, agent.Request) agent.Response { return f.resp }

func TestPodEvents(t *testing.T) {
	const args = "IgnoreUnknown=1;K8S_POD_NAMESPACE=shop;K8S_POD_NAME=web-1;K8S_POD_UID=uid-1"
	result := `{"cniVersion":"1.1.0","interfaces":[{"name":"owl0"},{"name":"owl1a2b"},{"name":"eth0","sandbox":"/run/netns/x"}],"ips":[{"address":"10.244.1.2/24","gateway":"10.244.1.1","interface":2}]}`
	tests := []struct {
		name   string
		req    agent.Request
		resp   agent.Response
		reason string // "" = no event
		has    []string
	}{
		{"ADD worked", agent.Request{Verb: "ADD", Args: args}, agent.Response{Stdout: result, TraceID: "abc"},
			"NetworkAttached", []string{"10.244.1.2/24", "owl1a2b", "owl0", "node worker", "Trace abc"}},
		{"ADD failed", agent.Request{Verb: "ADD", Args: args}, agent.Response{Error: cnitypes.NewError(102, "could not connect", "permission denied")},
			"NetworkFailed", []string{"could not connect", "permission denied"}},
		{"DEL failed", agent.Request{Verb: "DEL", Args: args}, agent.Response{Error: cnitypes.NewError(102, "stuck", "busy")},
			"NetworkCleanupFailed", []string{"stuck"}},
		{"DEL worked", agent.Request{Verb: "DEL", Args: args}, agent.Response{}, "", nil},
		{"CHECK", agent.Request{Verb: "CHECK", Args: args}, agent.Response{}, "", nil},
		{"not a Kubernetes runtime", agent.Request{Verb: "ADD"}, agent.Response{Stdout: result}, "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewClientset()
			p := &podEvents{next: fixed{tt.resp}, client: client, node: "worker"}
			if got := p.Handle(context.Background(), tt.req); got.Stdout != tt.resp.Stdout {
				t.Errorf("the answer was changed: %+v", got)
			}
			list, err := client.CoreV1().Events("shop").List(context.Background(), metav1.ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if tt.reason == "" {
				if len(list.Items) != 0 {
					t.Fatalf("unexpected event: %+v", list.Items[0])
				}
				return
			}
			if len(list.Items) != 1 {
				t.Fatalf("%d events, want 1", len(list.Items))
			}
			e := list.Items[0]
			if e.Reason != tt.reason || e.InvolvedObject.Name != "web-1" || e.InvolvedObject.UID != "uid-1" || e.InvolvedObject.Kind != "Pod" {
				t.Errorf("event = %+v", e)
			}
			for _, want := range tt.has {
				if !strings.Contains(e.Message, want) {
					t.Errorf("message lacks %q: %s", want, e.Message)
				}
			}
		})
	}
}

func TestInstall(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "image", "owlcni")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("binary v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(dir, "opt", "cni", "bin")
	// An older plugin is already there, as after an upgrade.
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "owlcni"), []byte("binary v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin, err := InstallPlugin(src, binDir)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(bin)
	info, _ := os.Stat(bin)
	if string(data) != "binary v2" || info.Mode().Perm() != 0o755 {
		t.Errorf("installed %q with mode %v", data, info.Mode().Perm())
	}

	conf, err := InstallConfig(filepath.Join(dir, "etc", "cni", "net.d"), cni.NetConf{
		AgentSocket: "/run/owlcni/agent.sock", Subnet: "10.244.1.0/24", Bridge: "owl0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(conf) != cni.ConfigFileName {
		t.Errorf("config file = %s", conf)
	}
	data, _ = os.ReadFile(conf)
	var list struct {
		CNIVersion, Name string
		Plugins          []map[string]any
	}
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatalf("the config is not JSON: %v\n%s", err, data)
	}
	if list.CNIVersion != cni.SpecVersion || list.Name != cni.NetworkName || len(list.Plugins) != 1 {
		t.Fatalf("config = %s", data)
	}
	p := list.Plugins[0]
	if p["type"] != "owlcni" || p["agentSocket"] != "/run/owlcni/agent.sock" || p["subnet"] != "10.244.1.0/24" {
		t.Errorf("plugin entry = %v", p)
	}
	if _, ok := p["failStep"]; ok {
		t.Errorf("empty settings must be left out: %v", p)
	}
	// Nothing but the two files: no temporary file is left behind.
	for _, d := range []string{binDir, filepath.Dir(conf)} {
		if entries, _ := os.ReadDir(d); len(entries) != 1 {
			t.Errorf("%s holds %d entries, want 1", d, len(entries))
		}
	}
}

func TestStateAPI(t *testing.T) {
	dir := t.TempDir()
	_, subnet, _ := net.ParseCIDR("10.244.1.0/24")
	alloc, err := ipam.NewFile(filepath.Join(dir, "ipam"), subnet)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := alloc.Allocate(context.Background(), "c1", "eth0", "shop/web-1"); err != nil {
		t.Fatal(err)
	}
	records := iface.Records{Dir: filepath.Join(dir, "ifaces")}
	if err := records.Save(&iface.Attachment{ContainerID: "c1", IfName: "eth0", Host: iface.Link{Name: "owl1a2b"}, Address: "10.244.1.2/24"}); err != nil {
		t.Fatal(err)
	}
	metrics := observe.NewMetrics()
	metrics.SetPool(1, 253)
	s := &stateServer{
		node: "worker", version: "test", podCIDR: "10.244.1.0/24", bridge: "owl0",
		alloc: alloc, records: records, router: &fakeRouter{}, metrics: metrics,
	}
	s.setWanted([]route.NodeRoute{{Node: "worker2", PodCIDR: "10.244.2.0/24", Via: "172.18.0.4"}})
	srv := httptest.NewServer(s.handler())
	defer srv.Close()

	get := func(path string) (int, string) {
		t.Helper()
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var b strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := resp.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		return resp.StatusCode, b.String()
	}

	code, body := get("/state")
	var st api.State
	if err := json.Unmarshal([]byte(body), &st); err != nil || code != 200 {
		t.Fatalf("GET /state = %d, %v\n%s", code, err, body)
	}
	if st.Node != "worker" || len(st.Leases) != 1 || st.Leases[0].Pod != "shop/web-1" ||
		len(st.Attachments) != 1 || st.Attachments[0].Host.Name != "owl1a2b" ||
		len(st.Routes.Wanted) != 1 || st.Routes.Wanted[0].Node != "worker2" {
		t.Errorf("state = %s", body)
	}
	if code, body := get("/metrics"); code != 200 || !strings.Contains(body, "owlcni_ipam_addresses_leased 1") {
		t.Errorf("GET /metrics = %d\n%s", code, body)
	}
	if code, _ := get("/healthz"); code != 200 {
		t.Errorf("GET /healthz = %d", code)
	}
	// The API is for reading.
	resp, err := http.Post(srv.URL+"/state", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /state = %d, want 405", resp.StatusCode)
	}
}

func TestWaitForPodCIDR(t *testing.T) {
	client := fake.NewClientset(node("worker", "10.244.1.0/24", "172.18.0.3"), node("bare", "", "172.18.0.9"))
	got, ip, err := waitForPodCIDR(context.Background(), client, "worker", time.Second)
	if err != nil || got != "10.244.1.0/24" || ip != "172.18.0.3" {
		t.Errorf("worker: %q, %q, %v", got, ip, err)
	}
	if _, _, err := waitForPodCIDR(context.Background(), client, "bare", 0); err == nil || !strings.Contains(err.Error(), "podCIDR") {
		t.Errorf("a node without a pod range: err = %v; want one that names .spec.podCIDR", err)
	}
	if _, _, err := waitForPodCIDR(context.Background(), client, "nope", 0); err == nil || !strings.Contains(err.Error(), "OWLCNI_NODE_NAME") {
		t.Errorf("an unknown node: err = %v; want one that names OWLCNI_NODE_NAME", err)
	}
}

// apiServer is a stateServer over a temporary directory with one pod,
// shop/web-1 (container c1), and the events of the ADD that built it.
func apiServer(t *testing.T, live *iface.State) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	_, subnet, _ := net.ParseCIDR("10.244.1.0/24")
	alloc, err := ipam.NewFile(filepath.Join(dir, "ipam"), subnet)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := alloc.Allocate(context.Background(), "c1", "eth0", "shop/web-1"); err != nil {
		t.Fatal(err)
	}
	records := iface.Records{Dir: filepath.Join(dir, "ifaces")}
	att := &iface.Attachment{
		ContainerID: "c1", IfName: "eth0", Netns: "/run/netns/x",
		Bridge: iface.Link{Name: "owl0"}, Host: iface.Link{Name: "owl1a2b"}, Pod: iface.Link{Name: "eth0", MAC: "02:00:00:00:00:02"},
		Address: "10.244.1.2/24", Gateway: "10.244.1.1",
	}
	if err := records.Save(att); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "events.jsonl")
	sink := observe.FileSink{Path: log}
	for _, e := range []observe.Event{
		{TraceID: "old", Verb: "ADD", Pod: "shop/web-1", ContainerID: "c0", Step: "ipam.allocate", Result: "ok"},
		{TraceID: "t1", Verb: "ADD", Pod: "shop/web-1", ContainerID: "c1", Step: "ipam.allocate", Result: "ok"},
		{TraceID: "t1", Verb: "ADD", Pod: "shop/web-1", ContainerID: "c1", Step: "iface.veth.create", Result: "ok"},
		{TraceID: "t2", Verb: "CHECK", Pod: "shop/web-1", ContainerID: "c1", Step: "x", Result: "ok"},
		{TraceID: "t3", Verb: "ADD", Pod: "shop/other", ContainerID: "c9", Step: "ipam.allocate", Result: "ok"},
	} {
		if err := sink.Write(e); err != nil {
			t.Fatal(err)
		}
	}
	s := &stateServer{
		node: "worker", version: "test", podCIDR: "10.244.1.0/24", bridge: "owl0",
		alloc: alloc, records: records, router: &fakeRouter{}, metrics: observe.NewMetrics(),
		eventLog: log,
		inspect: func(context.Context, string, string, string) (*iface.State, error) {
			return live, nil
		},
		conf: cni.NetConf{Subnet: "10.244.1.0/24", Bridge: "owl0", DataDir: dir},
	}
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	return srv, dir
}

func getJSON(t *testing.T, url string, into any) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
		t.Fatalf("GET %s: the answer is not JSON: %v", url, err)
	}
	return resp.StatusCode
}

func TestPodReport(t *testing.T) {
	healthy := &iface.State{
		HostVeth: "owl1a2b", HostExists: true, HostUp: true, HostMaster: "owl0",
		NetnsExists: true, PodExists: true, PodUp: true, PodMAC: "02:00:00:00:00:02",
		PodAddresses: []string{"10.244.1.2/24"}, DefaultGateway: "10.244.1.1",
	}
	srv, _ := apiServer(t, healthy)
	var r api.PodReport
	if code := getJSON(t, srv.URL+"/pods/shop/web-1", &r); code != 200 {
		t.Fatalf("status %d", code)
	}
	if r.Lease == nil || r.Lease.IP.String() != "10.244.1.2" || r.Attachment == nil || r.Live == nil {
		t.Fatalf("report = %+v", r)
	}
	if len(r.Differences) != 0 {
		t.Errorf("a healthy pod has differences: %v", r.Differences)
	}
	// The steps are those of the ADD for this container, not of an older
	// container of the same pod, of CHECK, or of another pod.
	if r.TraceID != "t1" || len(r.Steps) != 2 || r.Steps[1].Step != "iface.veth.create" {
		t.Errorf("trace %q, steps %+v", r.TraceID, r.Steps)
	}

	// Somebody removed the pod's default route and unplugged the veth.
	broken := *healthy
	broken.DefaultGateway, broken.HostMaster = "", ""
	srv, _ = apiServer(t, &broken)
	r = api.PodReport{}
	getJSON(t, srv.URL+"/pods/shop/web-1", &r)
	if len(r.Differences) != 2 {
		t.Errorf("differences = %v; want one for the route and one for the bridge", r.Differences)
	}

	var p api.Problem
	if code := getJSON(t, srv.URL+"/pods/shop/nope", &p); code != 404 || !strings.Contains(p.Message, "kubectl get pod -o wide") {
		t.Errorf("unknown pod: status %d, message %q", code, p.Message)
	}
}

func TestEventsAPI(t *testing.T) {
	srv, _ := apiServer(t, nil)
	var ev api.Events
	if code := getJSON(t, srv.URL+"/events", &ev); code != 200 || len(ev.Events) != 5 || ev.Node != "worker" {
		t.Fatalf("all events: status %d, %d events", code, len(ev.Events))
	}
	getJSON(t, srv.URL+"/events?pod=shop/web-1&verb=ADD", &ev)
	if len(ev.Events) != 3 {
		t.Errorf("pod and verb filter: %d events, want 3", len(ev.Events))
	}
	getJSON(t, srv.URL+"/events?trace=t1&limit=1", &ev)
	if len(ev.Events) != 1 || ev.Events[0].Step != "iface.veth.create" {
		t.Errorf("limit must keep the newest: %+v", ev.Events)
	}
	var p api.Problem
	if code := getJSON(t, srv.URL+"/events?limit=many", &p); code != 400 || !strings.Contains(p.Message, "limit") {
		t.Errorf("bad limit: status %d, %q", code, p.Message)
	}
}

func TestDryRunAPI(t *testing.T) {
	srv, dir := apiServer(t, nil)
	var d api.DryRun
	if code := getJSON(t, srv.URL+"/dry-run?pod=shop/new", &d); code != 200 {
		t.Fatalf("status %d", code)
	}
	if d.Pod != "shop/new" || len(d.Steps) == 0 || d.Steps[0].Step != "ipam.allocate" || d.Steps[0].Result != observe.ResultDryRun {
		t.Fatalf("dry run = %+v", d)
	}
	// .2 is taken by web-1, so the new pod would get .3.
	after, _ := json.Marshal(d.Steps[0].After)
	if !strings.Contains(string(after), `"ip":"10.244.1.3"`) {
		t.Errorf("planned address: %s", after)
	}
	// Nothing was taken, and the node's event log did not grow.
	leases, _ := filepath.Glob(filepath.Join(dir, "ipam", "*.json"))
	if len(leases) != 1 {
		t.Errorf("the dry run changed the leases: %v", leases)
	}
	var ev api.Events
	getJSON(t, srv.URL+"/events", &ev)
	if len(ev.Events) != 5 {
		t.Errorf("the dry run wrote %d event(s) to the node's log", len(ev.Events)-5)
	}
	var p api.Problem
	if code := getJSON(t, srv.URL+"/dry-run?pod=nonamespace", &p); code != 400 {
		t.Errorf("pod without a namespace: status %d", code)
	}
}
