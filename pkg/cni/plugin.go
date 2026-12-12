package cni

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/cni/pkg/types"
	"github.com/containernetworking/cni/pkg/version"

	"github.com/kKEo/owlcni/pkg/agent"
)

const (
	// ConfigFileName is the conflist the lab installs into /etc/cni/net.d.
	ConfigFileName = "10-owlcni.conflist"
	// NetworkName is the "name" of the network in that conflist.
	NetworkName = "owlcni"
	// PluginType is the "type" of OwlCNI's entry, and so the file name the
	// runtime looks for in /opt/cni/bin.
	PluginType = "owlcni"
)

// Run handles one CNI call: it reads the verb from CNI_COMMAND and the config
// from stdin, answers on stdout and returns the process exit code.
//
// The library's skel package does the dispatch and talks to os.Stdin and
// os.Stdout directly. To record the conversation, Run reads stdin first, lets
// skel work against pipes, and then both prints and logs what skel wrote.
func Run(about string) int {
	start := time.Now()
	verb := os.Getenv("CNI_COMMAND")
	lastTraceID, lastDryRun = "", false
	if verb == "" {
		// Somebody ran the binary by hand. Do not wait for a config on stdin:
		// say what this program is and how it is meant to be called.
		fmt.Fprintf(os.Stderr, "%s\nCNI protocol versions supported: %s\n", about, strings.Join(SupportedVersions, ", "))
		fmt.Fprintln(os.Stderr, "This is a CNI plugin: a container runtime runs it with CNI_COMMAND set and the network config on stdin.")
		fmt.Fprintln(os.Stderr, "To try it by hand: echo '{\"cniVersion\":\"1.1.0\"}' | CNI_COMMAND=VERSION owlcni")
		return 0
	}

	stdin, err := io.ReadAll(os.Stdin)
	if err != nil {
		return fail(types.NewError(types.ErrIOFailure,
			"owlcni could not read its config from stdin: the runtime must pipe the network config to the plugin",
			err.Error()))
	}

	inR, inW, err := os.Pipe()
	if err != nil {
		return fail(pipeError(err))
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return fail(pipeError(err))
	}
	go func() {
		_, _ = inW.Write(stdin)
		_ = inW.Close()
	}()
	captured := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(outR)
		captured <- b
	}()

	realStdin, realStdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = inR, outW

	exitCode := 0
	cniErr := skel.PluginMainFuncsWithError(skel.CNIFuncs{
		Add:    func(a *skel.CmdArgs) error { return dispatch("ADD", a) },
		Del:    func(a *skel.CmdArgs) error { return dispatch("DEL", a) },
		Check:  func(a *skel.CmdArgs) error { return dispatch("CHECK", a) },
		GC:     func(a *skel.CmdArgs) error { return dispatch("GC", a) },
		Status: func(a *skel.CmdArgs) error { return dispatch("STATUS", a) },
	}, version.PluginSupports(SupportedVersions...), about)
	if cniErr != nil {
		// The spec wants errors as JSON on stdout, not on stderr (Section 5).
		_ = cniErr.Print()
		exitCode = 1
	}

	_ = outW.Close()
	stdout := <-captured
	os.Stdin, os.Stdout = realStdin, realStdout
	_ = inR.Close()
	_ = outR.Close()

	_, _ = os.Stdout.Write(stdout)
	logCall(verb, stdin, stdout, exitCode, start)
	return exitCode
}

// lastTraceID is the trace of the call this process handled. Run writes it
// to the call log, so a line there leads to the trace and to the events.
var lastTraceID string

// TraceparentEnv names the environment variable that puts the CNI call into
// a trace the caller already has (a W3C traceparent value). Runtimes do not
// set it; tests and scripts that drive the plugin can.
const TraceparentEnv = "TRACEPARENT"

// ExplainEnv names the environment variable that turns a call into a dry
// run: OWLCNI_EXPLAIN=1 makes every step report what it would change and
// change nothing. It is for running the plugin by hand or with cnitool; a
// runtime does not set it, and a pod "added" this way has no network.
const ExplainEnv = "OWLCNI_EXPLAIN"

// lastDryRun says that the call this process handled was a dry run.
var lastDryRun bool

// dispatch hands one call to whoever does the work: the agent on this node
// when the config names its socket, this process otherwise.
func dispatch(verb string, args *skel.CmdArgs) error {
	conf, cerr := ParseConfig(args.StdinData)
	if cerr != nil {
		return cerr
	}
	req := agent.Request{
		Verb:        verb,
		ContainerID: args.ContainerID,
		Netns:       args.Netns,
		IfName:      args.IfName,
		Args:        args.Args,
		Path:        args.Path,
		Stdin:       string(args.StdinData),
		Traceparent: os.Getenv(TraceparentEnv),
		Explain:     explainRequested(),
	}
	lastDryRun = req.Explain

	var resp agent.Response
	if conf.AgentSocket == "" {
		resp = (&Handler{}).Handle(context.Background(), req)
	} else {
		var err error
		resp, err = agent.Client{Socket: conf.AgentSocket}.Call(context.Background(), req)
		if err != nil {
			return agentError(verb, conf.AgentSocket, err)
		}
	}
	lastTraceID = resp.TraceID
	if resp.Error != nil {
		return resp.Error
	}
	_, err := os.Stdout.WriteString(resp.Stdout)
	return err
}

func explainRequested() bool {
	switch os.Getenv(ExplainEnv) {
	case "", "0", "false", "no":
		return false
	}
	return true
}

// agentError is the CNI error for a call the agent did not answer.
//
// For STATUS it is code 50, "plugin not available": the kubelet then marks
// the node NotReady with this message, and no pod is scheduled onto a node
// that cannot give it a network. For the other verbs it is code 11, "try
// again later", because the runtime repeats those.
func agentError(verb, socket string, err error) *types.Error {
	code := types.ErrTryAgainLater
	if verb == "STATUS" {
		code = types.ErrPluginNotAvailable
	}
	what := "did not finish the call"
	if errors.Is(err, agent.ErrUnreachable) {
		what = "is not running"
	}
	return types.NewError(code,
		fmt.Sprintf("the OwlCNI agent on this node %s (socket %s): check that the owlcni-agent pod of this node is Running with `kubectl -n owlcni-system get pods -o wide`, and read its log with `kubectl -n owlcni-system logs <pod>`",
			what, socket),
		err.Error())
}

func pipeError(err error) *types.Error {
	return types.NewError(types.ErrIOFailure,
		"owlcni could not create a pipe: the node is probably out of file descriptors, check `ulimit -n`",
		err.Error())
}

// fail prints a CNI error to stdout and returns the exit code for it.
func fail(e *types.Error) int {
	_ = e.Print()
	return 1
}
