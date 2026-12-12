// Command owlctl inspects what OwlCNI did on a node and why: explain a pod's
// network setup from its lease, its interface record, the live kernel state
// and the trace of the ADD that built it; list leases, routes and events;
// and show, as a dry run, what ADD would do for a new pod.
//
// It talks to the agents through the Kubernetes API server, so a kubeconfig
// is all it needs. The commands are in internal/ctl.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/kKEo/owlcni/internal/buildinfo"
	"github.com/kKEo/owlcni/internal/ctl"
	"github.com/kKEo/owlcni/pkg/cni"
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Println(buildinfo.String("owlctl"))
		fmt.Printf("CNI spec %s\n", cni.SpecVersion)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(ctl.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, ctl.Connect))
}
