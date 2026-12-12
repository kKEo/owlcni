package ctl

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/kKEo/owlcni/internal/api"
)

// Usage is what `owlctl help` prints.
const Usage = `owlctl shows what OwlCNI built on a node, and why.

Usage:
  owlctl explain pod/NAME [-n NAMESPACE]   a pod's network story: address, interfaces, routes,
                                           recorded state against live state, and the trace
  owlctl explain --dry-run node/NAME       what ADD would do for a new pod on that node,
                                           step by step, without changing anything
  owlctl leases [--node NODE]              the pod addresses in use
  owlctl routes [--node NODE]              each node's routes to the other nodes' pods
  owlctl events [--node NODE] [--pod NAMESPACE/NAME] [--trace ID] [--verb VERB]
                [--limit N] [--full]       the steps OwlCNI took, oldest first
  owlctl version                           the version and the CNI spec OwlCNI targets

Flags for every command:
  --context NAME      kubeconfig context (default: the current one; the lab's is kind-owlcni)
  --kubeconfig FILE   kubeconfig file (default: $KUBECONFIG or ~/.kube/config)
  -o json             print the agent's answer as JSON
`

// options are the flags of all commands; each command reads what it needs.
type options struct {
	kubeconfig, context string
	namespace           string
	node, pod           string
	trace, verb         string
	limit               int
	full, dryRun        bool
	output              string
	jaegerURL           string
}

// parse reads flags that may stand before, between or after the other
// arguments, as people type them: `explain pod/web-1 -n shop`.
func parse(args []string, errOut io.Writer) (options, []string, error) {
	var o options
	fs := flag.NewFlagSet("owlctl", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.kubeconfig, "kubeconfig", "", "")
	fs.StringVar(&o.context, "context", "", "")
	fs.StringVar(&o.namespace, "namespace", "default", "")
	fs.StringVar(&o.namespace, "n", "default", "")
	fs.StringVar(&o.node, "node", "", "")
	fs.StringVar(&o.pod, "pod", "", "")
	fs.StringVar(&o.trace, "trace", "", "")
	fs.StringVar(&o.verb, "verb", "", "")
	fs.IntVar(&o.limit, "limit", 0, "")
	fs.BoolVar(&o.full, "full", false, "")
	fs.BoolVar(&o.dryRun, "dry-run", false, "")
	fs.StringVar(&o.output, "output", "text", "")
	fs.StringVar(&o.output, "o", "text", "")
	fs.StringVar(&o.jaegerURL, "jaeger-url", "http://localhost:16686", "")

	for _, a := range args {
		if a == "-h" || a == "--help" || a == "-help" {
			return o, []string{"help"}, nil
		}
	}
	var rest []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return o, nil, fmt.Errorf("%v; `owlctl help` lists the flags", err)
		}
		args = fs.Args()
		// Parse stops at the first argument that is not a flag: keep it
		// and go on with what follows.
		if len(args) > 0 {
			rest = append(rest, args[0])
			args = args[1:]
		}
	}
	if o.output != "text" && o.output != "json" {
		return o, nil, fmt.Errorf("-o must be text or json, not %q", o.output)
	}
	_ = errOut
	return o, rest, nil
}

// Connector opens the cluster; main passes Connect, tests a fake.
type Connector func(kubeconfig, kubeContext string) (Cluster, error)

// Run is owlctl without its version command: it runs one command and
// returns the exit code. 0 is success, 1 a failure, 2 a wrong call, and 3
// means "it worked and found a problem" (routes that do not match).
func Run(ctx context.Context, args []string, out, errOut io.Writer, connect Connector) int {
	// Flags may stand anywhere, also before the command, as with kubectl.
	o, words, err := parse(args, errOut)
	if err != nil {
		fmt.Fprintf(errOut, "owlctl: %v\n", err)
		return 2
	}
	if len(words) == 0 {
		fmt.Fprint(errOut, Usage)
		return 2
	}
	cmd, rest := words[0], words[1:]
	if cmd == "help" {
		fmt.Fprint(out, Usage)
		return 0
	}
	usage := func(msg string) int {
		fmt.Fprintf(errOut, "owlctl: %s\n", msg)
		return 2
	}

	var run func(Cluster) (int, error)
	switch cmd {
	case "explain":
		if len(rest) != 1 {
			return usage("explain needs one target: `owlctl explain pod/NAME [-n NAMESPACE]` or `owlctl explain --dry-run node/NAME`")
		}
		kind, name, ok := strings.Cut(rest[0], "/")
		switch {
		case o.dryRun && ok && kind == "node" && name != "":
			run = func(c Cluster) (int, error) { return dryRun(ctx, c, o, name, out) }
		case o.dryRun:
			return usage("a dry run is for a node: `owlctl explain --dry-run node/NAME` (it shows what ADD would do for a new pod there)")
		case ok && (kind == "pod" || kind == "pods" || kind == "po") && name != "":
			run = func(c Cluster) (int, error) { return explain(ctx, c, o, name, out) }
		default:
			return usage(fmt.Sprintf("explain does not understand %q: write `pod/NAME`, for example `owlctl explain pod/web-1 -n shop`", rest[0]))
		}
	case "leases", "routes", "events":
		if len(rest) != 0 {
			return usage(fmt.Sprintf("%s takes flags only, not %q; `owlctl help` lists them", cmd, rest[0]))
		}
		run = map[string]func(Cluster) (int, error){
			"leases": func(c Cluster) (int, error) { return leases(ctx, c, o, out) },
			"routes": func(c Cluster) (int, error) { return routes(ctx, c, o, out) },
			"events": func(c Cluster) (int, error) { return events(ctx, c, o, out) },
		}[cmd]
	default:
		fmt.Fprintf(errOut, "owlctl: unknown command %q\n\n%s", cmd, Usage)
		return 2
	}

	cluster, err := connect(o.kubeconfig, o.context)
	if err == nil {
		var code int
		if code, err = run(cluster); err == nil {
			return code
		}
	}
	var advice *AdviceError
	if errors.As(err, &advice) {
		fmt.Fprintf(errOut, "owlctl: %v\n", advice)
	} else {
		fmt.Fprintf(errOut, "owlctl: %v\nCheck that the cluster is reachable with `kubectl get nodes` and that OwlCNI runs with `make lab-status`.\n", err)
	}
	return 1
}

func printJSON(out io.Writer, v any) (int, error) {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return 0, enc.Encode(v)
}

func explain(ctx context.Context, c Cluster, o options, name string, out io.Writer) (int, error) {
	node, err := c.NodeOfPod(ctx, o.namespace, name)
	if err != nil {
		return 0, err
	}
	var report api.PodReport
	if err := c.Agent(ctx, node, "pods/"+url.PathEscape(o.namespace)+"/"+url.PathEscape(name), nil, &report); err != nil {
		return 0, err
	}
	if o.output == "json" {
		return printJSON(out, report)
	}
	RenderExplain(out, report, o.jaegerURL)
	return 0, nil
}

func dryRun(ctx context.Context, c Cluster, o options, node string, out io.Writer) (int, error) {
	pod := o.pod
	if pod == "" {
		pod = o.namespace + "/dry-run"
	}
	var d api.DryRun
	if err := c.Agent(ctx, node, "dry-run", url.Values{"pod": {pod}}, &d); err != nil {
		return 0, err
	}
	if o.output == "json" {
		return printJSON(out, d)
	}
	RenderDryRun(out, d)
	return 0, nil
}

// nodesOf returns the node named with --node, or all nodes.
func nodesOf(ctx context.Context, c Cluster, o options) ([]string, error) {
	if o.node != "" {
		return []string{o.node}, nil
	}
	return c.Nodes(ctx)
}

func states(ctx context.Context, c Cluster, o options) ([]api.State, error) {
	nodes, err := nodesOf(ctx, c, o)
	if err != nil {
		return nil, err
	}
	var out []api.State
	for _, n := range nodes {
		var st api.State
		if err := c.Agent(ctx, n, "state", nil, &st); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

func leases(ctx context.Context, c Cluster, o options, out io.Writer) (int, error) {
	sts, err := states(ctx, c, o)
	if err != nil {
		return 0, err
	}
	if o.output == "json" {
		return printJSON(out, sts)
	}
	RenderLeases(out, sts)
	return 0, nil
}

func routes(ctx context.Context, c Cluster, o options, out io.Writer) (int, error) {
	sts, err := states(ctx, c, o)
	if err != nil {
		return 0, err
	}
	if o.output == "json" {
		return printJSON(out, sts)
	}
	if RenderRoutes(out, sts) > 0 {
		return 3, nil
	}
	return 0, nil
}

func events(ctx context.Context, c Cluster, o options, out io.Writer) (int, error) {
	nodes, err := nodesOf(ctx, c, o)
	if err != nil {
		return 0, err
	}
	q := url.Values{}
	for key, v := range map[string]string{"pod": o.pod, "trace": o.trace, "verb": strings.ToUpper(o.verb)} {
		if v != "" {
			q.Set(key, v)
		}
	}
	if o.limit > 0 {
		q.Set("limit", strconv.Itoa(o.limit))
	}
	var lists []api.Events
	for _, n := range nodes {
		var ev api.Events
		if err := c.Agent(ctx, n, "events", q, &ev); err != nil {
			return 0, err
		}
		lists = append(lists, ev)
	}
	if o.output == "json" {
		return printJSON(out, lists)
	}
	RenderEvents(out, lists, o.full)
	return 0, nil
}
