// Command owlcni is the CNI plugin binary. The container runtime runs it once
// per CNI call (ADD, DEL, CHECK, GC, STATUS, VERSION), passing the verb in the
// CNI_COMMAND environment variable and the network config on stdin.
//
// It is kept thin on purpose: parse the request, start the trace, forward it
// to the node agent over a Unix socket and print the agent's answer.
//
// Milestone 3: there is no agent yet, so the plugin does the work itself. ADD
// leases an address and connects the pod to the node bridge, DEL undoes both,
// CHECK compares the result with the kernel's state. Each call is one JSON
// line in /var/log/owlcni/calls.jsonl and one trace; each step of it is a
// span of that trace and one line in /var/log/owlcni/events.jsonl.
package main

import (
	"fmt"
	"os"

	"github.com/kKEo/owlcni/internal/buildinfo"
	"github.com/kKEo/owlcni/pkg/cni"
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println(buildinfo.String("owlcni"))
		fmt.Printf("CNI spec %s\n", cni.SpecVersion)
		return
	}
	// With no CNI_COMMAND set, Run prints what the program is and how to call it.
	os.Exit(cni.Run("CNI plugin " + buildinfo.String("owlcni")))
}
