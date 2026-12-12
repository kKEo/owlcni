//go:build netns

// These tests change real routes and nftables rules, inside a network
// namespace of their own. They need root on Linux: run `make test-netns`.

package route

import (
	"context"
	"net"
	"os/exec"
	"strings"
	"testing"

	"github.com/containernetworking/plugins/pkg/ns"
	"github.com/containernetworking/plugins/pkg/testutils"
	"github.com/vishvananda/netlink"
)

// inNode runs fn inside a fresh namespace that looks like a node: one
// interface with the address 172.18.0.2/24, so that 172.18.0.x are neighbours.
func inNode(t *testing.T, fn func()) {
	t.Helper()
	node, err := testutils.NewNS()
	if err != nil {
		t.Fatalf("create a network namespace (run as root, see `make test-netns`): %v", err)
	}
	t.Cleanup(func() {
		_ = node.Close()
		_ = testutils.UnmountNS(node)
	})
	err = node.Do(func(ns.NetNS) error {
		eth := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: "eth0"}}
		if err := netlink.LinkAdd(eth); err != nil {
			return err
		}
		if err := netlink.AddrAdd(eth, &netlink.Addr{IPNet: &net.IPNet{IP: net.IPv4(172, 18, 0, 2), Mask: net.CIDRMask(24, 32)}}); err != nil {
			return err
		}
		if err := netlink.LinkSetUp(eth); err != nil {
			return err
		}
		fn()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRealRoutes(t *testing.T) {
	inNode(t, func() {
		ctx := context.Background()
		s := NewStatic()
		want := []NodeRoute{
			{Node: "worker", PodCIDR: "10.244.1.0/24", Via: "172.18.0.3"},
			{Node: "worker2", PodCIDR: "10.244.2.0/24", Via: "172.18.0.4"},
		}
		if err := s.Sync(ctx, want); err != nil {
			t.Fatal(err)
		}
		out, _ := exec.Command("ip", "route", "show", "proto", "158").CombinedOutput()
		for _, line := range []string{"10.244.1.0/24 via 172.18.0.3", "10.244.2.0/24 via 172.18.0.4"} {
			if !strings.Contains(string(out), line) {
				t.Errorf("`ip route show proto 158` lacks %q:\n%s", line, out)
			}
		}

		// A route somebody else made must survive every sync.
		if out, err := exec.Command("ip", "route", "add", "10.99.0.0/24", "via", "172.18.0.9").CombinedOutput(); err != nil {
			t.Fatalf("ip route add: %v: %s", err, out)
		}
		want[1].Via = "172.18.0.5"
		if err := s.Sync(ctx, want[1:]); err != nil {
			t.Fatal(err)
		}
		got, err := s.List(ctx)
		if err != nil || len(got) != 1 || got[0].PodCIDR != "10.244.2.0/24" || got[0].Via != "172.18.0.5" {
			t.Errorf("List = %+v, %v", got, err)
		}
		out, _ = exec.Command("ip", "route").CombinedOutput()
		if !strings.Contains(string(out), "10.99.0.0/24 via 172.18.0.9") {
			t.Errorf("the foreign route is gone:\n%s", out)
		}

		// A next hop that is not a neighbour is refused by the kernel.
		err = s.Sync(ctx, []NodeRoute{{Node: "far", PodCIDR: "10.244.7.0/24", Via: "192.0.2.1"}})
		if err == nil {
			t.Error("a route through an address that is not on the node's network was accepted")
		}
	})
}

func TestRealNAT(t *testing.T) {
	if _, err := exec.LookPath("nft"); err != nil {
		t.Skip("nft is not installed")
	}
	inNode(t, func() {
		ctx := context.Background()
		n := &Node{}
		nat := NAT{Bridge: "owl0", ClusterCIDR: "10.244.0.0/16"}
		if err := n.ApplyNAT(ctx, nat); err != nil {
			t.Fatal(err)
		}
		out, err := runNFT(ctx, "", "list", "table", "ip", NATTable)
		if err != nil {
			t.Fatal(err)
		}
		// What nft prints back must count as "no difference", or the agent
		// would rewrite the table on every start.
		if normalize(out) != normalize(nat.Ruleset()) {
			t.Errorf("nft prints the table differently from Ruleset():\n%s\nwant:\n%s", out, nat.Ruleset())
		}
		nat.ClusterCIDR = "10.200.0.0/16"
		if err := n.ApplyNAT(ctx, nat); err != nil {
			t.Fatalf("replacing the table: %v", err)
		}
		out, _ = runNFT(ctx, "", "list", "table", "ip", NATTable)
		if !strings.Contains(out, "10.200.0.0/16") || strings.Contains(out, "10.244.0.0/16") {
			t.Errorf("the table was not replaced:\n%s", out)
		}
	})
}
