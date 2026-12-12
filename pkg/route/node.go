package route

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/kKEo/owlcni/pkg/observe"
)

// ForwardingFile is the kernel switch for forwarding IPv4 packets between
// interfaces. With "0" a node drops every packet that is not for itself, and
// a pod could talk to nothing but its own node.
const ForwardingFile = "/proc/sys/net/ipv4/ip_forward"

// NATTable is the name of OwlCNI's nftables table.
const NATTable = "owlcni"

// Node sets up the two things a node needs once, before any pod: packet
// forwarding and address translation.
type Node struct {
	Recorder *observe.Recorder
	// ForwardingFile is ForwardingFile unless a test points it elsewhere.
	ForwardingFile string
	// nft runs the nft program with the given arguments and stdin; tests
	// replace it.
	nft func(ctx context.Context, stdin string, args ...string) (string, error)
}

// NAT says which traffic is translated.
type NAT struct {
	// Bridge is the node bridge the pods are plugged into.
	Bridge string
	// ClusterCIDR is the pod range of the whole cluster, for example
	// 10.244.0.0/16.
	ClusterCIDR string
}

// Ruleset returns the nftables rules for n, in the text form `nft -f` reads
// and `nft list table ip owlcni` prints.
//
// Rule 1, hairpin: a pod calls a Service and kube-proxy picks a backend on
// the same node. The packet goes pod A -> bridge -> node (address rewritten
// to pod B) -> bridge -> pod B. B would answer A directly across the bridge,
// the node would never see the answer and could not turn B's address back
// into the Service's; A would drop it. Giving the packet the node's address
// as source makes the answer come back through the node.
//
// Rule 2, leaving the pod network: nothing outside the cluster has a route
// to a pod address, so a packet from a pod to anywhere else leaves with the
// node's address. Pod-to-pod traffic keeps its addresses.
func (n NAT) Ruleset() string {
	return fmt.Sprintf(`table ip %[1]s {
	chain postrouting {
		type nat hook postrouting priority srcnat; policy accept;
		iifname "%[2]s" oifname "%[2]s" ct status dnat masquerade comment "owlcni: service backend on the same node"
		ip saddr %[3]s ip daddr != %[3]s masquerade comment "owlcni: pod traffic that leaves the pod network"
	}
}
`, NATTable, n.Bridge, n.ClusterCIDR)
}

func runNFT(ctx context.Context, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "nft", args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("nft %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errOut.String()))
	}
	return out.String(), nil
}

// EnableForwarding switches IPv4 forwarding on. It is a step only when it
// changes something.
func (n *Node) EnableForwarding(ctx context.Context) error {
	path := n.ForwardingFile
	if path == "" {
		path = ForwardingFile
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	before := strings.TrimSpace(string(data))
	if before == "1" {
		return nil
	}
	return n.Recorder.Step(ctx, "node.forwarding.enable", path, before, func(context.Context) (any, error) {
		// #nosec G306 -- a file under /proc/sys; the mode is the kernel's.
		if err := os.WriteFile(path, []byte("1\n"), 0o644); err != nil {
			return before, fmt.Errorf("write 1 to %s: %w", path, err)
		}
		return "1", nil
	})
}

// ApplyNAT makes the node's nftables table match nat.Ruleset(). The table is
// OwlCNI's own, so replacing it whole cannot disturb kube-proxy's rules. It
// is a step only when the table differs.
func (n *Node) ApplyNAT(ctx context.Context, nat NAT) error {
	nft := n.nft
	if nft == nil {
		nft = runNFT
	}
	want := nat.Ruleset()
	// A missing table is an error for nft; for us it is "nothing there yet".
	have, _ := nft(ctx, "", "list", "table", "ip", NATTable)
	if normalize(have) == normalize(want) {
		return nil
	}
	var before any
	if strings.TrimSpace(have) != "" {
		before = have
	}
	return n.Recorder.Step(ctx, "node.nat.apply", "table ip "+NATTable, before, func(ctx context.Context) (any, error) {
		// One transaction: declare the table (so that deleting it cannot
		// fail), delete it, write it again. The kernel swaps the rules in
		// one go; there is no moment without them.
		script := fmt.Sprintf("table ip %[1]s\ndelete table ip %[1]s\n%s", NATTable, want)
		if _, err := nft(ctx, script, "-f", "-"); err != nil {
			return nil, err
		}
		after, err := nft(ctx, "", "list", "table", "ip", NATTable)
		if err != nil {
			return nil, err
		}
		return after, nil
	})
}

// normalize removes the differences between what we write and what nft
// prints back that do not change the meaning: indentation and blank lines.
func normalize(ruleset string) string {
	var lines []string
	for _, l := range strings.Split(ruleset, "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}
