//go:build netns

// These tests create real bridges, veth pairs and network namespaces, so they
// need root on Linux. Run them with `make test-netns`.

package iface

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"testing"

	"github.com/containernetworking/plugins/pkg/ns"
	"github.com/containernetworking/plugins/pkg/testutils"
	"github.com/vishvananda/netlink"
)

const testBridge = "owltest0"

func newPod(t *testing.T) ns.NetNS {
	t.Helper()
	podNS, err := testutils.NewNS()
	if err != nil {
		t.Fatalf("create a network namespace (run as root, see `make test-netns`): %v", err)
	}
	t.Cleanup(func() {
		_ = podNS.Close()
		_ = testutils.UnmountNS(podNS)
	})
	return podNS
}

// ping sends one echo request from inside a pod's namespace and, when no
// answer comes, fails the test with what the pod and the node looked like.
func ping(t *testing.T, from ns.NetNS, target string) {
	t.Helper()
	err := from.Do(func(ns.NetNS) error {
		out, err := exec.Command("ping", "-c", "1", "-W", "2", target).CombinedOutput()
		if err != nil {
			for _, args := range [][]string{{"addr"}, {"route"}, {"neigh"}} {
				more, _ := exec.Command("ip", args...).CombinedOutput()
				out = append(out, more...)
			}
			t.Logf("inside the pod:\n%s", out)
		}
		return err
	})
	if err != nil {
		node, _ := exec.Command("ip", "addr").CombinedOutput()
		t.Errorf("ping to %s failed: %v\non the node:\n%s", target, err, node)
	}
}

func cleanBridge(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		if l, err := netlink.LinkByName(testBridge); err == nil {
			_ = netlink.LinkDel(l)
		}
	})
}

func request(id string, podNS ns.NetNS, ip string) Request {
	return Request{
		ContainerID: id,
		IfName:      "eth0",
		Netns:       podNS.Path(),
		Bridge:      testBridge,
		Address:     &net.IPNet{IP: net.ParseIP(ip).To4(), Mask: net.CIDRMask(24, 32)},
		Gateway:     net.ParseIP("10.99.0.1").To4(),
	}
}

func TestAttachInspectDetach(t *testing.T) {
	ctx := context.Background()
	cleanBridge(t)
	p := New(t.TempDir())
	podNS := newPod(t)
	req := request("container-1", podNS, "10.99.0.2")

	att, err := p.Attach(ctx, req)
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if att.Bridge.Name != testBridge || att.Bridge.MAC == "" || att.Host.MAC == "" || att.Pod.MAC == "" {
		t.Errorf("attachment lacks names or MACs: %+v", att)
	}
	if att.Pod.Sandbox != podNS.Path() || att.Address != "10.99.0.2/24" || att.Gateway != "10.99.0.1" {
		t.Errorf("attachment = %+v", att)
	}

	rec, err := p.Record("container-1", "eth0")
	if err != nil || rec == nil {
		t.Fatalf("Record = %v, %v", rec, err)
	}
	st, err := p.Inspect(ctx, "container-1", "eth0", podNS.Path())
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if diffs := Verify(rec, st); len(diffs) != 0 {
		t.Errorf("a fresh attachment differs from its record: %v (state %+v)", diffs, st)
	}

	// The pod reaches its gateway: the whole path works, not just the config.
	ping(t, podNS, "10.99.0.1")

	// The spec: a second ADD for a name that exists must fail.
	if _, err := p.Attach(ctx, req); !errors.Is(err, ErrExists) {
		t.Errorf("second Attach = %v; want ErrExists", err)
	}
	if st, _ := p.Inspect(ctx, "container-1", "eth0", podNS.Path()); st == nil || !st.PodExists || !st.HostExists {
		t.Errorf("the failed second Attach damaged the first: %+v", st)
	}

	if err := p.Detach(ctx, "container-1", "eth0"); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	st, err = p.Inspect(ctx, "container-1", "eth0", podNS.Path())
	if err != nil {
		t.Fatalf("Inspect after Detach: %v", err)
	}
	if st.HostExists || st.PodExists {
		t.Errorf("after Detach an interface is left: %+v", st)
	}
	if rec, _ := p.Record("container-1", "eth0"); rec != nil {
		t.Errorf("after Detach the record is left: %+v", rec)
	}
	// DEL may come twice.
	if err := p.Detach(ctx, "container-1", "eth0"); err != nil {
		t.Errorf("second Detach: %v", err)
	}
}

func TestTwoPodsReachEachOther(t *testing.T) {
	ctx := context.Background()
	cleanBridge(t)
	p := New(t.TempDir())
	a, b := newPod(t), newPod(t)

	if _, err := p.Attach(ctx, request("pod-a", a, "10.99.0.2")); err != nil {
		t.Fatalf("Attach a: %v", err)
	}
	if _, err := p.Attach(ctx, request("pod-b", b, "10.99.0.3")); err != nil {
		t.Fatalf("Attach b: %v", err)
	}
	t.Cleanup(func() {
		_ = p.Detach(ctx, "pod-a", "eth0")
		_ = p.Detach(ctx, "pod-b", "eth0")
	})

	ping(t, a, "10.99.0.3")
}

func TestDetachAfterTheNamespaceIsGone(t *testing.T) {
	ctx := context.Background()
	cleanBridge(t)
	p := New(t.TempDir())
	podNS, err := testutils.NewNS()
	if err != nil {
		t.Fatalf("create a network namespace: %v", err)
	}
	path := podNS.Path()
	if _, err := p.Attach(ctx, request("gone", podNS, "10.99.0.2")); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	_ = podNS.Close()
	if err := testutils.UnmountNS(podNS); err != nil {
		t.Fatalf("remove the namespace: %v", err)
	}

	st, err := p.Inspect(ctx, "gone", "eth0", path)
	if err != nil {
		t.Fatalf("Inspect with a missing namespace: %v", err)
	}
	if st.NetnsExists {
		t.Error("Inspect says the namespace still exists")
	}
	if err := p.Detach(ctx, "gone", "eth0"); err != nil {
		t.Errorf("Detach with a missing namespace: %v", err)
	}
}

func TestEnsureBridgeRefusesAnotherLinkType(t *testing.T) {
	attrs := netlink.NewLinkAttrs()
	attrs.Name = testBridge
	if err := netlink.LinkAdd(&netlink.Dummy{LinkAttrs: attrs}); err != nil {
		t.Fatalf("create a dummy link: %v", err)
	}
	cleanBridge(t)
	gw := &net.IPNet{IP: net.ParseIP("10.99.0.1").To4(), Mask: net.CIDRMask(24, 32)}
	if _, err := New(t.TempDir()).EnsureBridge(context.Background(), testBridge, gw, 1500); err == nil {
		t.Error("EnsureBridge accepted a dummy interface as the bridge")
	}
}
