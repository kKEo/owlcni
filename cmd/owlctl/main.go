// Command owlctl is the learner's inspection tool. Its main command,
// "owlctl explain pod/<name>", will print a pod's network story: its IP, the
// interfaces and routes created for it, and links to the trace that made them.
//
// Milestone 0 ships only "owlctl version". explain arrives in Milestone 5.
package main

import (
	"fmt"
	"os"

	"github.com/kKEo/owlcni/internal/buildinfo"
	"github.com/kKEo/owlcni/pkg/cni"
)

const usage = `owlctl inspects what OwlCNI did on a node and why.

Usage:
  owlctl version            print the version and the CNI spec OwlCNI targets
  owlctl explain pod/NAME   print a pod's network story (Milestone 5)
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version", "--version":
		fmt.Println(buildinfo.String("owlctl"))
		fmt.Printf("CNI spec %s\n", cni.SpecVersion)
	case "explain":
		fmt.Fprintln(os.Stderr, "owlctl explain is not implemented yet (it arrives in Milestone 5)")
		os.Exit(1)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
}
