package cni

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/cni/pkg/types"
	"github.com/containernetworking/cni/pkg/version"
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
	lastTraceID = ""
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
		Add:    cmdAdd,
		Del:    cmdDel,
		Check:  cmdCheck,
		GC:     cmdGC,
		Status: cmdStatus,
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
