package cni

import (
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/cni/pkg/types"
	current "github.com/containernetworking/cni/pkg/types/100"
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

	// FixedAddress and FixedGateway are what ADD answers in Milestone 1, where
	// no interface is created yet. They come from 192.0.2.0/24, a range
	// reserved for documentation (RFC 5737), so nobody mistakes them for a
	// working pod address.
	FixedAddress = "192.0.2.2/24"
	// FixedGateway is the gateway that goes with FixedAddress.
	FixedGateway = "192.0.2.1"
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

// cmdAdd answers ADD with a fixed result. Milestone 1 creates no interface:
// the point is to see what the runtime sends and what it accepts as an answer.
func cmdAdd(args *skel.CmdArgs) error {
	conf, cerr := ParseConfig(args.StdinData)
	if cerr != nil {
		return cerr
	}
	ip, ipNet, err := net.ParseCIDR(FixedAddress)
	if err != nil {
		return fmt.Errorf("fixed address: %w", err)
	}
	result := &current.Result{
		CNIVersion: current.ImplementedSpecVersion,
		// The runtime reads the pod IP from the interface named CNI_IFNAME,
		// so the result names it even though it does not exist yet.
		Interfaces: []*current.Interface{{Name: args.IfName, Sandbox: args.Netns}},
		IPs: []*current.IPConfig{{
			Interface: current.Int(0),
			Address:   net.IPNet{IP: ip, Mask: ipNet.Mask},
			Gateway:   net.ParseIP(FixedGateway),
		}},
	}
	// PrintResult converts to the version on input: a runtime that asked in
	// 1.0.0 must get 1.0.0 back.
	return types.PrintResult(result, conf.CNIVersion)
}

// cmdDel, cmdCheck, cmdGC and cmdStatus succeed without doing anything: ADD
// created nothing, so there is nothing to remove, compare or collect.
// Returning nil prints nothing and exits 0, which is the success answer for
// all four verbs.

func cmdDel(args *skel.CmdArgs) error {
	_, cerr := ParseConfig(args.StdinData)
	return asError(cerr)
}

func cmdCheck(args *skel.CmdArgs) error {
	_, cerr := ParseConfig(args.StdinData)
	return asError(cerr)
}

func cmdGC(args *skel.CmdArgs) error {
	_, cerr := ParseConfig(args.StdinData)
	return asError(cerr)
}

func cmdStatus(args *skel.CmdArgs) error {
	_, cerr := ParseConfig(args.StdinData)
	return asError(cerr)
}

// asError turns a nil *types.Error into a nil error. Returning the typed nil
// directly would give skel a non-nil interface value.
func asError(e *types.Error) error {
	if e == nil {
		return nil
	}
	return e
}
