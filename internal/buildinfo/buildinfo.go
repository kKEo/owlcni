// Package buildinfo holds the version string stamped into every OwlCNI binary.
//
// The Makefile sets Version at link time:
//
//	go build -ldflags "-X github.com/kKEo/owlcni/internal/buildinfo.Version=v0.1.0"
package buildinfo

import "fmt"

// Version is overwritten by -ldflags at build time. "dev" means an unstamped build.
var Version = "dev"

// String returns a one-line description such as "owlctl dev (milestone 7)".
func String(program string) string {
	return fmt.Sprintf("%s %s (milestone %d)", program, Version, Milestone)
}

// Milestone is the build-plan milestone this tree implements.
const Milestone = 7
