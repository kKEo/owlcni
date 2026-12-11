//go:build netns

// The full ADD, CHECK, DEL cycle against the real kernel. It needs root on
// Linux: run it with `make test-netns`.

package cni

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/containernetworking/plugins/pkg/ns"
	"github.com/containernetworking/plugins/pkg/testutils"
	"github.com/vishvananda/netlink"

	"github.com/kKEo/owlcni/pkg/iface"
)

func TestRealAddCheckDel(t *testing.T) {
	const bridge = "owlcnitest0"
	podNS, err := testutils.NewNS()
	if err != nil {
		t.Fatalf("create a network namespace (run as root, see `make test-netns`): %v", err)
	}
	t.Cleanup(func() {
		_ = podNS.Close()
		_ = testutils.UnmountNS(podNS)
		if l, err := netlink.LinkByName(bridge); err == nil {
			_ = netlink.LinkDel(l)
		}
	})
	saved := testNetns
	testNetns = podNS.Path()
	t.Cleanup(func() { testNetns = saved })

	dir := t.TempDir()
	cfg := func(extra string) string {
		return `{"cniVersion":"1.1.0","name":"owlcni","type":"owlcni","subnet":"10.98.0.0/24","bridge":"` + bridge +
			`","dataDir":"` + dir + `"` + extra + `}`
	}

	add := runPlugin(t, "ADD", cfg(""))
	if add.exit != 0 {
		t.Fatalf("ADD: %s", add.stdout)
	}
	var res addResult
	if err := json.Unmarshal([]byte(add.stdout), &res); err != nil {
		t.Fatalf("ADD result is not JSON: %v\n%s", err, add.stdout)
	}
	if len(res.IPs) != 1 || res.IPs[0].Address != "10.98.0.2/24" {
		t.Fatalf("ips = %+v", res.IPs)
	}
	for _, i := range res.Interfaces {
		if i.Mac == "" {
			t.Errorf("interface %s has no MAC in the result", i.Name)
		}
	}

	// The proof that it is more than bookkeeping: the pod reaches its gateway.
	err = podNS.Do(func(ns.NetNS) error {
		out, err := exec.Command("ping", "-c", "1", "-W", "2", "10.98.0.1").CombinedOutput()
		if err != nil {
			t.Logf("%s", out)
		}
		return err
	})
	if err != nil {
		t.Errorf("ping from the pod to the gateway failed: %v", err)
	}

	check := cfg(`,"prevResult":` + add.stdout)
	if c := runPlugin(t, "CHECK", check); c.exit != 0 {
		t.Errorf("CHECK of a healthy pod failed: %s", c.stdout)
	}

	// Break the pod the way a curious learner would, and CHECK must notice.
	err = podNS.Do(func(ns.NetNS) error {
		l, err := netlink.LinkByName("eth0")
		if err != nil {
			return err
		}
		return netlink.LinkSetDown(l)
	})
	if err != nil {
		t.Fatalf("set eth0 down: %v", err)
	}
	c := runPlugin(t, "CHECK", check)
	if c.exit == 0 || !strings.Contains(c.stdout, "is down") {
		t.Errorf("CHECK did not notice that eth0 is down: exit = %d, stdout = %s", c.exit, c.stdout)
	}

	// A second ADD must fail and leave the first alone.
	if c := runPlugin(t, "ADD", cfg("")); c.exit == 0 {
		t.Errorf("second ADD succeeded: %s", c.stdout)
	}

	for i := 1; i <= 2; i++ {
		if c := runPlugin(t, "DEL", cfg("")); c.exit != 0 {
			t.Fatalf("DEL number %d: %s", i, c.stdout)
		}
	}
	if _, err := netlink.LinkByName(iface.HostVethName("abc123", "eth0")); err == nil {
		t.Error("the host interface is left after DEL")
	}
	for _, sub := range []string{"ipam", "ifaces"} {
		left, _ := filepath.Glob(filepath.Join(dir, sub, "*.json"))
		if len(left) != 0 {
			t.Errorf("files left in %s after DEL: %v", sub, left)
		}
	}
	if _, err := os.Stat(podNS.Path()); err != nil {
		t.Errorf("DEL must not remove the namespace, the runtime owns it: %v", err)
	}
}
