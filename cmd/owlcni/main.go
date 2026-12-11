// Command owlcni is the CNI plugin binary. The container runtime runs it once
// per CNI call (ADD, DEL, CHECK, GC, STATUS, VERSION), passing the verb in the
// CNI_COMMAND environment variable and the network config on stdin.
//
// It is kept thin on purpose: parse the request, start the trace, forward it
// to the node agent over a Unix socket and print the agent's answer.
//
// Milestone 0 ships only this skeleton. The binary is not installed on the
// lab nodes yet, which is why the nodes stay NotReady. Milestone 1 adds VERSION
// and a JSON log of every call.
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
	fmt.Fprintf(os.Stderr, "%s: CNI verbs are not implemented yet (they arrive in Milestone 1)\n",
		buildinfo.String("owlcni"))
	os.Exit(1)
}
