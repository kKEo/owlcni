//go:build e2e

// Package e2e tests OwlCNI on a real cluster: the kind lab, with OwlCNI
// installed by `make lab-install` (or `make lab-observe`, which also checks
// the traces in Jaeger). Run it with `make test-e2e`.
//
// The tests drive the cluster with kubectl, the same way the guides do, so a
// failing step can be repeated by hand.
package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	namespace = "owlcni-e2e"
	system    = "owlcni-system"
	image     = "docker.io/library/busybox:1.36"
)

var (
	kubeContext = envOr("OWLCNI_CONTEXT", "kind-owlcni")
	// The two nodes the test pods are pinned to.
	nodeA = envOr("OWLCNI_E2E_NODE_A", "owlcni-worker")
	nodeB = envOr("OWLCNI_E2E_NODE_B", "owlcni-worker2")
)

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// kubectl runs kubectl against the lab and returns its output.
func kubectl(args ...string) (string, error) {
	cmd := exec.Command("kubectl", append([]string{"--context", kubeContext}, args...)...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("kubectl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errOut.String()))
	}
	return out.String(), nil
}

func must(t *testing.T, args ...string) string {
	t.Helper()
	out, err := kubectl(args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func apply(manifest string) error {
	cmd := exec.Command("kubectl", "--context", kubeContext, "apply", "-f", "-")
	cmd.Stdin = strings.NewReader(manifest)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("kubectl apply: %w: %s", err, out)
	}
	return nil
}

// eventually retries fn until it returns nil or the time is up.
func eventually(t *testing.T, what string, timeout time.Duration, fn func() error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var err error
	for {
		if err = fn(); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: still failing after %s: %v", what, timeout, err)
		}
		time.Sleep(2 * time.Second)
	}
}

func podManifest(name, app, node, command string) string {
	return fmt.Sprintf(`
apiVersion: v1
kind: Pod
metadata:
  name: %s
  namespace: %s
  labels: {app: %s}
spec:
  nodeName: %s
  terminationGracePeriodSeconds: 0
  containers:
    - name: main
      image: %s
      command: ["sh", "-c", %q]
`, name, namespace, app, node, image, command)
}

// startPod creates a pod on a node and waits until it is Ready.
func startPod(t *testing.T, name, node, command string) {
	t.Helper()
	startPodOf(t, name, name, node, command)
}

// startPodOf is startPod for a pod with the label app=<app>, so that a
// Service can select it.
func startPodOf(t *testing.T, name, app, node, command string) {
	t.Helper()
	if err := apply(podManifest(name, app, node, command)); err != nil {
		t.Fatal(err)
	}
	if _, err := kubectl("-n", namespace, "wait", "--for=condition=Ready", "pod/"+name, "--timeout=180s"); err != nil {
		desc, _ := kubectl("-n", namespace, "describe", "pod", name)
		t.Fatalf("pod %s did not become Ready: %v\n%s", name, err, desc)
	}
}

func podIP(t *testing.T, name string) string {
	t.Helper()
	return must(t, "-n", namespace, "get", "pod", name, "-o", "jsonpath={.status.podIP}")
}

func execIn(pod string, command ...string) (string, error) {
	return kubectl(append([]string{"-n", namespace, "exec", pod, "--"}, command...)...)
}

func ping(t *testing.T, from, ip string) {
	t.Helper()
	if out, err := execIn(from, "ping", "-c", "2", "-W", "2", ip); err != nil {
		t.Errorf("%s cannot ping %s: %v\n%s", from, ip, err, out)
	}
}

// agentState is GET /state of the agent on a node, fetched through the API
// server (which can reach any port on a node).
type agentState struct {
	Node   string `json:"node"`
	Leases []struct {
		IP  string `json:"ip"`
		Pod string `json:"pod"`
	} `json:"leases"`
	Attachments []struct {
		ContainerID string `json:"container_id"`
		Address     string `json:"address"`
		Host        struct {
			Name string `json:"name"`
		} `json:"host"`
	} `json:"attachments"`
	Routes struct {
		Module            string `json:"module"`
		Wanted, Installed []struct {
			PodCIDR string `json:"pod_cidr"`
			Via     string `json:"via"`
		}
	} `json:"routes"`
}

func stateOf(t *testing.T, node string) agentState {
	t.Helper()
	raw := must(t, "get", "--raw", "/api/v1/nodes/"+node+":9477/proxy/state")
	var st agentState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		t.Fatalf("state of %s is not JSON: %v\n%s", node, err, raw)
	}
	return st
}

func TestMain(m *testing.M) {
	if out, err := kubectl("-n", system, "rollout", "status", "daemonset/owlcni-agent", "--timeout=60s"); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: OwlCNI is not running in the cluster of context %q. Run `make lab lab-install` first (or `make lab-observe` to test the traces too).\n%v\n%s\n", kubeContext, err, out)
		os.Exit(1)
	}
	// A namespace of our own, fresh for every run.
	_, _ = kubectl("delete", "namespace", namespace, "--ignore-not-found", "--wait=true", "--timeout=120s")
	if _, err := kubectl("create", "namespace", namespace); err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		os.Exit(1)
	}
	code := m.Run()
	if os.Getenv("OWLCNI_E2E_KEEP") == "" {
		_, _ = kubectl("delete", "namespace", namespace, "--wait=false")
	} else {
		fmt.Fprintf(os.Stderr, "e2e: namespace %s is kept; delete it with `kubectl delete namespace %s`\n", namespace, namespace)
	}
	os.Exit(code)
}

// The pods most tests share: two on node A, one on node B.
func sharedPods(t *testing.T) {
	t.Helper()
	if _, err := kubectl("-n", namespace, "get", "pod", "b1"); err == nil {
		return
	}
	startPod(t, "a1", nodeA, "sleep 86400")
	startPod(t, "a2", nodeA, "sleep 86400")
	startPod(t, "b1", nodeB, "sleep 86400")
}

func TestPodsOnOneNode(t *testing.T) {
	sharedPods(t)
	ping(t, "a1", podIP(t, "a2"))
	ping(t, "a2", podIP(t, "a1"))
}

func TestPodsOnDifferentNodes(t *testing.T) {
	sharedPods(t)
	ping(t, "a1", podIP(t, "b1"))
	ping(t, "b1", podIP(t, "a1"))

	// Each node has exactly one route per other node, and the kernel agrees
	// with what the agent wants.
	nodes := strings.Fields(must(t, "get", "nodes", "-o", "jsonpath={.items[*].metadata.name}"))
	for _, n := range []string{nodeA, nodeB} {
		st := stateOf(t, n)
		if len(st.Routes.Wanted) != len(nodes)-1 || len(st.Routes.Installed) != len(st.Routes.Wanted) {
			t.Errorf("%s: %d routes wanted, %d installed, with %d nodes in the cluster", n, len(st.Routes.Wanted), len(st.Routes.Installed), len(nodes))
		}
	}
}

// TestRoutingModule checks that cross-node traffic takes the way the lab's
// routing module promises: through the tunnel with VXLAN, as plain routed
// packets with static routes. `make test-e2e ROUTING=vxlan` (or static)
// switches the lab and tells the test what to expect.
func TestRoutingModule(t *testing.T) {
	module := stateOf(t, nodeA).Routes.Module
	if want := os.Getenv("OWLCNI_E2E_ROUTING"); want != "" && module != want {
		t.Fatalf("the lab runs the routing module %q, the test was asked for %q", module, want)
	}
	// Pods made for this test, so that their MTU is the current module's.
	startPod(t, "mod-a", nodeA, "sleep 86400")
	startPod(t, "mod-b", nodeB, "sleep 86400")
	agent := agentPodOn(t, nodeA)
	tunnelled := func() int {
		out, err := kubectl("-n", system, "exec", agent, "--", "cat", "/sys/class/net/owlvx0/statistics/tx_packets")
		if err != nil {
			return -1 // no tunnel interface
		}
		n := 0
		_, _ = fmt.Sscanf(strings.TrimSpace(out), "%d", &n)
		return n
	}
	mtu := strings.TrimSpace(must(t, "-n", namespace, "exec", "mod-a", "--", "cat", "/sys/class/net/eth0/mtu"))

	before := tunnelled()
	ping(t, "mod-a", podIP(t, "mod-b"))
	after := tunnelled()

	switch module {
	case "vxlan":
		if before < 0 || after-before < 2 {
			t.Errorf("two pings crossed the nodes, but owlvx0 on %s sent %d more packets (from %d to %d): the traffic does not use the tunnel", nodeA, after-before, before, after)
		}
		if mtu != "1450" {
			t.Errorf("pod MTU = %s; with VXLAN it must leave 50 bytes for the tunnel (1450 on the lab's 1500-byte network)", mtu)
		}
		// A packet as large as the pod's MTU allows must fit through the
		// tunnel in one piece: 1450 = 20 (IP) + 8 (ICMP) + 1422.
		if out, err := execIn("mod-a", "ping", "-c", "1", "-W", "2", "-s", "1422", podIP(t, "mod-b")); err != nil {
			t.Errorf("a full-size packet did not get through the tunnel: %v\n%s", err, out)
		}
	case "static":
		if before >= 0 {
			t.Errorf("the static module left the tunnel interface owlvx0 on %s", nodeA)
		}
		if mtu != "1500" {
			t.Errorf("pod MTU = %s, want 1500 with static routes", mtu)
		}
	default:
		t.Errorf("unknown routing module %q in the agent's state", module)
	}
	must(t, "-n", namespace, "delete", "pod", "mod-a", "mod-b", "--wait=false")
}

func TestPodReachesANodeAddress(t *testing.T) {
	sharedPods(t)
	// The agent on the other node listens on the node's own address. A pod
	// reaches it only when forwarding and the NAT rule for traffic that
	// leaves the pod network work.
	ip := must(t, "get", "node", nodeB, "-o", `jsonpath={.status.addresses[?(@.type=="InternalIP")].address}`)
	out, err := execIn("a1", "wget", "-q", "-T", "5", "-O", "-", "http://"+ip+":9477/healthz")
	if err != nil || strings.TrimSpace(out) != "ok" {
		t.Errorf("a1 cannot reach the agent on %s (%s): %v %q", nodeB, ip, err, out)
	}
}

func TestService(t *testing.T) {
	sharedPods(t)
	// One backend on each node, so the client on node A meets both cases:
	// a backend on its own node (the hairpin rule) and one across nodes.
	serve := "mkdir /www && hostname > /www/index.html && httpd -f -p 8080 -h /www"
	startPodOf(t, "web-a", "web", nodeA, serve)
	startPodOf(t, "web-b", "web", nodeB, serve)
	err := apply(fmt.Sprintf(`
apiVersion: v1
kind: Service
metadata: {name: web, namespace: %s}
spec:
  selector: {app: web}
  ports: [{port: 80, targetPort: 8080}]
`, namespace))
	if err != nil {
		t.Fatal(err)
	}

	seen := map[string]int{}
	eventually(t, "both backends answer through the Service", 90*time.Second, func() error {
		// The name goes through cluster DNS, which is a Service itself.
		out, err := execIn("a1", "sh", "-c", fmt.Sprintf("for i in $(seq 1 12); do wget -q -T 3 -O - http://web.%s.svc.cluster.local/ || echo FAILED; done", namespace))
		if err != nil {
			return err
		}
		for _, line := range strings.Fields(out) {
			seen[line]++
		}
		if seen["FAILED"] > 0 {
			n := seen["FAILED"]
			seen["FAILED"] = 0
			return fmt.Errorf("%d of 12 requests failed; answers so far: %v", n, seen)
		}
		if seen["web-a"] == 0 || seen["web-b"] == 0 {
			return fmt.Errorf("not every backend answered yet: %v", seen)
		}
		return nil
	})
}

// Addresses are reused: a new pod gets the address of one that left, with
// another MAC. Whoever talked to the old pod must reach the new one at once,
// not after its ARP entry has timed out. This is what the gratuitous ARP of
// the iface.pod.announce step is for.
func TestAReusedAddressWorksAtOnce(t *testing.T) {
	sharedPods(t)
	serve := "mkdir /www && hostname > /www/index.html && httpd -f -p 8080 -h /www"
	fetch := func(ip string) (string, error) {
		return execIn("a1", "wget", "-q", "-T", "2", "-O", "-", "http://"+ip+":8080/")
	}
	// The same on both nodes: a1 reaches the first across the bridge, the
	// second through two nodes, so pod and node ARP tables are both tried.
	for _, node := range []string{nodeA, nodeB} {
		startPod(t, "reuse-1", node, serve)
		ip := podIP(t, "reuse-1")
		eventually(t, "a1 reaches the first pod", 30*time.Second, func() error {
			_, err := fetch(ip)
			return err
		})
		must(t, "-n", namespace, "delete", "pod", "reuse-1", "--wait=true", "--timeout=60s")
		// The address is free once the runtime has sent DEL, which can be
		// a moment after the pod object is gone.
		eventually(t, "the first pod's address is released", 30*time.Second, func() error {
			for _, l := range stateOf(t, node).Leases {
				if l.IP == ip {
					return fmt.Errorf("%s is still leased", ip)
				}
			}
			return nil
		})

		startPod(t, "reuse-2", node, serve)
		if got := podIP(t, "reuse-2"); got != ip {
			t.Errorf("%s: the new pod got %s, not the released %s; the allocator should hand out the lowest free address", node, got, ip)
		} else if out, err := fetch(ip); err != nil || strings.TrimSpace(out) != "reuse-2" {
			t.Errorf("%s: the first request to the reused address %s failed: %v %q", node, ip, err, out)
		}
		must(t, "-n", namespace, "delete", "pod", "reuse-2", "--wait=true", "--timeout=60s")
	}
}

// owlctl runs the owlctl of this tree against the lab.
func owlctl(args ...string) (string, error) {
	cmd := exec.Command("go", append([]string{"run", "../../cmd/owlctl", "--context", kubeContext}, args...)...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("owlctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errOut.String()))
	}
	return out.String(), nil
}

func TestOwlctlExplain(t *testing.T) {
	sharedPods(t)
	ip := podIP(t, "a1")
	out, err := owlctl("explain", "pod/a1", "-n", namespace)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Pod " + namespace + "/a1 on node " + nodeA,
		ip + "/24, leased from the node's range",
		"plugged into owl0",
		"default route via ",
		"agree: the kernel has what OwlCNI recorded",
		"ipam.allocate",
		"iface.pod.announce",
		"/trace/",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("explain lacks %q:\n%s", want, out)
		}
	}

	if !regexp.MustCompile(regexp.QuoteMeta(nodeB) + ` +installed`).MatchString(out) {
		t.Errorf("explain does not show the route to %s as installed:\n%s", nodeB, out)
	}

	// Break the pod behind OwlCNI's back: explain must say what differs.
	// Pull a2's cable out of the bridge, from the node's side.
	ip2 := podIP(t, "a2")
	veth := ""
	for _, a := range stateOf(t, nodeA).Attachments {
		if strings.HasPrefix(a.Address, ip2+"/") {
			veth = a.Host.Name
		}
	}
	if veth == "" {
		t.Fatalf("no attachment record for a2 (%s) on %s", ip2, nodeA)
	}
	agent := agentPodOn(t, nodeA)
	must(t, "-n", system, "exec", agent, "--", "ip", "link", "set", veth, "nomaster")
	t.Cleanup(func() {
		_, _ = kubectl("-n", system, "exec", agent, "--", "ip", "link", "set", veth, "master", "owl0")
	})
	out, err = owlctl("explain", "pod/a2", "-n", namespace)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "1 difference(s)") || !strings.Contains(out, "NOT plugged into a bridge") {
		t.Errorf("explain does not report the unplugged interface:\n%s", out)
	}
	must(t, "-n", system, "exec", agent, "--", "ip", "link", "set", veth, "master", "owl0")
	out, err = owlctl("explain", "pod/a2", "-n", namespace)
	if err != nil || !strings.Contains(out, "agree: the kernel has what OwlCNI recorded") {
		t.Errorf("with the interface plugged in again, explain still sees a difference: %v\n%s", err, out)
	}

	if out, err := owlctl("leases", "--node", nodeA); err != nil || !strings.Contains(out, namespace+"/a1") {
		t.Errorf("leases: %v\n%s", err, out)
	}
	if out, err := owlctl("routes"); err != nil || strings.Contains(out, "MISSING") {
		t.Errorf("routes: %v\n%s", err, out)
	}
	if out, err := owlctl("events", "--pod", namespace+"/a1", "--verb", "add"); err != nil || !strings.Contains(out, "iface.veth.create") {
		t.Errorf("events: %v\n%s", err, out)
	}
}

func TestOwlctlDryRunChangesNothing(t *testing.T) {
	sharedPods(t)
	before := stateOf(t, nodeA)
	out, err := owlctl("explain", "--dry-run", "node/"+nodeA)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Nothing was changed", "ipam.allocate", "iface.veth.create", "iface.record.save", "The pod would get "} {
		if !strings.Contains(out, want) {
			t.Errorf("the dry run lacks %q:\n%s", want, out)
		}
	}
	after := stateOf(t, nodeA)
	if len(after.Leases) != len(before.Leases) || len(after.Attachments) != len(before.Attachments) {
		t.Errorf("the dry run changed the node: %d leases and %d records before, %d and %d after",
			len(before.Leases), len(before.Attachments), len(after.Leases), len(after.Attachments))
	}
	// No interface for the pretend container either.
	links, err := kubectl("-n", system, "exec", agentPodOn(t, nodeA), "--", "ip", "-o", "link")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(links, "master owl0"); n != len(after.Attachments) {
		t.Errorf("%d interfaces are plugged into owl0, but the node has %d attachment records", n, len(after.Attachments))
	}
}

func agentPodOn(t *testing.T, node string) string {
	t.Helper()
	return must(t, "-n", system, "get", "pods", "-l", "app=owlcni-agent", "--field-selector", "spec.nodeName="+node, "-o", "jsonpath={.items[0].metadata.name}")
}

var traceRE = regexp.MustCompile(`Trace ([0-9a-f]{32})`)

func TestEventsAndTrace(t *testing.T) {
	startPod(t, "traced", nodeA, "sleep 86400")
	ip := podIP(t, "traced")

	// 1. The Event on the Pod: what `kubectl describe pod` shows.
	var message string
	eventually(t, "the agent posts an Event on the pod", 30*time.Second, func() error {
		out, err := kubectl("-n", namespace, "get", "events", "--field-selector", "involvedObject.name=traced,reason=NetworkAttached", "-o", "jsonpath={.items[*].message}")
		if err != nil {
			return err
		}
		if out == "" {
			return fmt.Errorf("no NetworkAttached event yet")
		}
		message = out
		return nil
	})
	if !strings.Contains(message, ip+"/") || !strings.Contains(message, nodeA) {
		t.Errorf("the event does not name the pod's address %s and node %s: %s", ip, nodeA, message)
	}
	m := traceRE.FindStringSubmatch(message)
	if m == nil {
		t.Fatalf("the event carries no trace ID: %s", message)
	}
	traceID := m[1]

	// 2. The event log on the node: one line per step, all of that trace.
	agentPod := must(t, "-n", system, "get", "pods", "-l", "app=owlcni-agent", "--field-selector", "spec.nodeName="+nodeA, "-o", "jsonpath={.items[0].metadata.name}")
	lines := must(t, "-n", system, "exec", agentPod, "--", "grep", traceID, "/var/log/owlcni/events.jsonl")
	wantSteps := []string{"ipam.allocate", "iface.veth.create", "iface.veth.plug", "iface.pod.address", "iface.pod.up", "iface.pod.route", "iface.pod.announce", "iface.record.save"}
	for _, step := range wantSteps {
		if !strings.Contains(lines, `"step":"`+step+`"`) {
			t.Errorf("the event log has no %s for trace %s:\n%s", step, traceID, lines)
		}
	}
	if !strings.Contains(lines, `"pod":"`+namespace+`/traced"`) {
		t.Errorf("the events do not name the pod:\n%s", lines)
	}

	// 3. The trace in Jaeger, when the lab has one.
	jaeger, err := kubectl("-n", system, "get", "pods", "-l", "app=jaeger", "-o", "jsonpath={.items[0].metadata.name}")
	if err != nil || jaeger == "" {
		t.Log("no Jaeger in the lab (`make lab-observe` starts one): the trace is not checked")
		return
	}
	eventually(t, "the trace arrives in Jaeger", 60*time.Second, func() error {
		raw, err := kubectl("get", "--raw", "/api/v1/namespaces/"+system+"/pods/"+jaeger+":16686/proxy/api/v3/traces/"+traceID)
		if err != nil {
			return err
		}
		for _, span := range append([]string{"CNI ADD"}, wantSteps...) {
			if !strings.Contains(raw, `"name":"`+span+`"`) {
				return fmt.Errorf("the trace has no span %q yet", span)
			}
		}
		return nil
	})
}

func TestDeleteLeavesNothingBehind(t *testing.T) {
	startPod(t, "short-lived", nodeA, "sleep 86400")
	ip := podIP(t, "short-lived")
	has := func() (lease, attachment bool) {
		st := stateOf(t, nodeA)
		for _, l := range st.Leases {
			lease = lease || l.IP == ip
		}
		for _, a := range st.Attachments {
			attachment = attachment || strings.HasPrefix(a.Address, ip+"/")
		}
		return
	}
	if lease, att := has(); !lease || !att {
		t.Fatalf("a running pod with %s: lease %v, attachment record %v; want both", ip, lease, att)
	}
	must(t, "-n", namespace, "delete", "pod", "short-lived", "--wait=true", "--timeout=60s")
	eventually(t, "lease and record of the deleted pod are gone", 30*time.Second, func() error {
		if lease, att := has(); lease || att {
			return fmt.Errorf("left behind for %s: lease %v, attachment record %v", ip, lease, att)
		}
		return nil
	})
}

func TestAgentRestart(t *testing.T) {
	sharedPods(t)
	selector := []string{"-n", system, "get", "pods", "-l", "app=owlcni-agent", "--field-selector", "spec.nodeName=" + nodeA, "-o", "jsonpath={.items[0].metadata.name}"}
	old := must(t, selector...)
	must(t, "-n", system, "delete", "pod", old, "--wait=true", "--timeout=60s")

	// The pods' interfaces and the routes are in the kernel, not in the
	// agent: traffic goes on while the agent is away.
	ping(t, "a1", podIP(t, "b1"))

	eventually(t, "a new agent runs on "+nodeA, 90*time.Second, func() error {
		name, err := kubectl(selector...)
		if err != nil || name == "" || name == old {
			return fmt.Errorf("no new agent pod yet (%q, %v)", name, err)
		}
		_, err = kubectl("-n", system, "wait", "--for=condition=Ready", "pod/"+name, "--timeout=5s")
		return err
	})
	// The new agent knows the old leases: a new pod gets a new address and
	// reaches the old pods.
	startPod(t, "after-restart", nodeA, "sleep 86400")
	if ip := podIP(t, "after-restart"); ip == podIP(t, "a1") || ip == podIP(t, "a2") {
		t.Errorf("the new pod got %s, which another pod already has", ip)
	}
	ping(t, "after-restart", podIP(t, "a1"))
	ping(t, "after-restart", podIP(t, "b1"))
}

// TestWithoutTheAgentTheNodeIsNotReady takes the agents away. Run it last:
// it changes the whole cluster for a minute.
func TestWithoutTheAgentTheNodeIsNotReady(t *testing.T) {
	sharedPods(t)
	readyMessage := func() string {
		out, _ := kubectl("get", "node", nodeA, "-o", `jsonpath={.status.conditions[?(@.type=="Ready")].status} {.status.conditions[?(@.type=="Ready")].message}`)
		return out
	}
	// A node selector no node matches removes every agent pod.
	must(t, "-n", system, "patch", "daemonset", "owlcni-agent", "--type=merge", "-p", `{"spec":{"template":{"spec":{"nodeSelector":{"owlcni.dev/e2e-no-such-label":"true"}}}}}`)
	restored := false
	restore := func() {
		if restored {
			return
		}
		restored = true
		_, _ = kubectl("-n", system, "patch", "daemonset", "owlcni-agent", "--type=json", "-p", `[{"op":"remove","path":"/spec/template/spec/nodeSelector"}]`)
		_, _ = kubectl("-n", system, "rollout", "status", "daemonset/owlcni-agent", "--timeout=120s")
		_, _ = kubectl("wait", "--for=condition=Ready", "nodes", "--all", "--timeout=120s")
	}
	t.Cleanup(restore)

	eventually(t, "the kubelet reports the node NotReady with the plugin's message", 120*time.Second, func() error {
		msg := readyMessage()
		if !strings.HasPrefix(msg, "False") || !strings.Contains(msg, "OwlCNI agent") {
			return fmt.Errorf("Ready condition of %s is %q; want False with the plugin's STATUS message", nodeA, msg)
		}
		return nil
	})
	// Pods that run keep their network.
	ping(t, "a1", podIP(t, "b1"))

	restore()
	if msg := readyMessage(); !strings.HasPrefix(msg, "True") {
		t.Errorf("with the agents back, %s is still not Ready: %s", nodeA, msg)
	}
	startPod(t, "after-outage", nodeA, "sleep 86400")
	ping(t, "after-outage", podIP(t, "b1"))
}
