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

// twoNodes builds two namespaces joined by a veth pair, 172.18.0.2 and
// 172.18.0.3: two nodes on one network.
func twoNodes(t *testing.T) (a, b ns.NetNS) {
	t.Helper()
	var nodes []ns.NetNS
	for i := 0; i < 2; i++ {
		n, err := testutils.NewNS()
		if err != nil {
			t.Fatalf("create a network namespace (run as root, see `make test-netns`): %v", err)
		}
		t.Cleanup(func() {
			_ = n.Close()
			_ = testutils.UnmountNS(n)
		})
		nodes = append(nodes, n)
	}
	a, b = nodes[0], nodes[1]
	err := a.Do(func(ns.NetNS) error {
		attrs := netlink.NewLinkAttrs()
		attrs.Name = "eth0"
		return netlink.LinkAdd(&netlink.Veth{LinkAttrs: attrs, PeerName: "eth0", PeerNamespace: netlink.NsFd(int(b.Fd()))})
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range nodes {
		err := n.Do(func(ns.NetNS) error {
			eth, err := netlink.LinkByName("eth0")
			if err != nil {
				return err
			}
			if err := netlink.AddrAdd(eth, &netlink.Addr{IPNet: &net.IPNet{IP: net.IPv4(172, 18, 0, byte(2+i)), Mask: net.CIDRMask(24, 32)}}); err != nil {
				return err
			}
			return netlink.LinkSetUp(eth)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return a, b
}

func TestRealVXLANTunnel(t *testing.T) {
	a, b := twoNodes(t)
	ctx := context.Background()
	type node struct {
		ns   ns.NetNS
		cfg  VXLANConfig
		peer NodeRoute
	}
	nodes := []node{
		{a, VXLANConfig{NodeIP: "172.18.0.2", PodCIDR: "10.244.1.0/24"}, NodeRoute{Node: "b", PodCIDR: "10.244.2.0/24", Via: "172.18.0.3"}},
		{b, VXLANConfig{NodeIP: "172.18.0.3", PodCIDR: "10.244.2.0/24"}, NodeRoute{Node: "a", PodCIDR: "10.244.1.0/24", Via: "172.18.0.2"}},
	}
	for _, n := range nodes {
		_ = n.ns.Do(func(ns.NetNS) error {
			v := NewVXLAN(n.cfg)
			if err := v.Sync(ctx, []NodeRoute{n.peer}); err != nil {
				t.Fatalf("Sync on %s: %v", n.cfg.NodeIP, err)
			}
			got, err := v.List(ctx)
			if err != nil || len(got) != 1 || got[0].PodCIDR != n.peer.PodCIDR || got[0].Via != n.peer.Via {
				t.Errorf("List on %s = %+v, %v", n.cfg.NodeIP, got, err)
			}
			// What the kernel has must count as "nothing to do", or the
			// agent would rebuild the tunnel on every sync.
			k := netlinkVXLAN{}
			want, err := k.want(n.cfg)
			if err != nil || *k.device() != *want {
				t.Errorf("device on %s = %+v, want %+v (%v)", n.cfg.NodeIP, k.device(), want, err)
			}
			return nil
		})
	}

	// From a's tunnel end to b's: the packet crosses in UDP.
	_ = a.Do(func(ns.NetNS) error {
		out, err := exec.Command("ping", "-c", "1", "-W", "2", "10.244.2.0").CombinedOutput()
		if err != nil {
			more, _ := exec.Command("sh", "-c", "ip -d link show owlvx0; ip route; ip neigh; bridge fdb show dev owlvx0").CombinedOutput()
			t.Errorf("no answer through the tunnel: %v\n%s\n%s", err, out, more)
		}
		stats, _ := exec.Command("ip", "-s", "link", "show", VXLANDevice).CombinedOutput()
		if !strings.Contains(string(stats), "vxlan") && !strings.Contains(string(stats), VXLANDevice) {
			t.Errorf("no %s: %s", VXLANDevice, stats)
		}
		return nil
	})

	// The peer moves to another address; then it leaves; then the tunnel goes.
	_ = a.Do(func(ns.NetNS) error {
		v := NewVXLAN(nodes[0].cfg)
		moved := nodes[0].peer
		moved.Via = "172.18.0.9"
		if err := v.Sync(ctx, []NodeRoute{moved}); err != nil {
			t.Fatal(err)
		}
		fdb, _ := exec.Command("bridge", "fdb", "show", "dev", VXLANDevice).CombinedOutput()
		if !strings.Contains(string(fdb), "dst 172.18.0.9") || strings.Contains(string(fdb), "dst 172.18.0.3") {
			t.Errorf("the FDB entry did not follow the node:\n%s", fdb)
		}
		if err := v.Sync(ctx, nil); err != nil {
			t.Fatal(err)
		}
		out, _ := exec.Command("sh", "-c", "ip route show proto 158; ip neigh show dev owlvx0; bridge fdb show dev owlvx0 | grep dst").CombinedOutput()
		if strings.TrimSpace(string(out)) != "" {
			t.Errorf("entries are left after the peer went:\n%s", out)
		}
		if err := RemoveVXLANDevice(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := netlink.LinkByName(VXLANDevice); err == nil {
			t.Errorf("%s is still there", VXLANDevice)
		}
		return nil
	})
}

// A node switched from static routes to VXLAN, and back: each module must
// take over the other's routes instead of failing on them.
func TestRealSwitchBetweenModules(t *testing.T) {
	inNode(t, func() {
		ctx := context.Background()
		peers := []NodeRoute{{Node: "worker", PodCIDR: "10.244.1.0/24", Via: "172.18.0.3"}}
		static := NewStatic()
		vx := NewVXLAN(VXLANConfig{NodeIP: "172.18.0.2", PodCIDR: "10.244.0.0/24"})

		if err := static.Sync(ctx, peers); err != nil {
			t.Fatal(err)
		}
		if err := vx.Sync(ctx, peers); err != nil {
			t.Fatalf("VXLAN over static routes: %v", err)
		}
		out, _ := exec.Command("ip", "route", "show", "proto", "158").CombinedOutput()
		if !strings.Contains(string(out), "10.244.1.0/24 via 10.244.1.0 dev owlvx0") || strings.Count(string(out), "10.244.1.0/24") != 1 {
			t.Errorf("after the switch to VXLAN:\n%s", out)
		}

		if err := RemoveVXLANDevice(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if err := static.Sync(ctx, peers); err != nil {
			t.Fatalf("static after VXLAN: %v", err)
		}
		out, _ = exec.Command("ip", "route", "show", "proto", "158").CombinedOutput()
		if !strings.Contains(string(out), "10.244.1.0/24 via 172.18.0.3") {
			t.Errorf("after the switch back to static:\n%s", out)
		}
	})
}
