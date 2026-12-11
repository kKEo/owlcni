// Command owlcni-agent is the per-node agent, run as a DaemonSet. It will
// install the plugin binary and CNI config on the node, own the node's state
// (IP leases, interface records), program routes to other nodes and export
// traces, events and metrics.
//
// Milestone 0 ships only this skeleton. The agent arrives in Milestone 4.
package main

import (
	"fmt"
	"os"

	"github.com/kKEo/owlcni/internal/buildinfo"
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println(buildinfo.String("owlcni-agent"))
		return
	}
	fmt.Fprintf(os.Stderr, "%s: the agent is not implemented yet (it arrives in Milestone 4)\n",
		buildinfo.String("owlcni-agent"))
	os.Exit(1)
}
