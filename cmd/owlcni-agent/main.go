// Command owlcni-agent is the per-node agent, run as a DaemonSet.
//
// On start it reads the node's pod range from Kubernetes, switches packet
// forwarding on, writes the NAT rules, copies the plugin binary into
// /opt/cni/bin and writes the CNI config into /etc/cni/net.d. From then on
// it answers the plugin's CNI calls on /run/owlcni/agent.sock, keeps one
// route per other node, sends traces, writes events and serves /metrics and
// /state.
//
// Every setting is a flag with an environment variable as its default, so
// the DaemonSet configures it with env entries: see deploy/owlcni.yaml.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/kKEo/owlcni/internal/buildinfo"
	"github.com/kKEo/owlcni/internal/daemon"
	"github.com/kKEo/owlcni/pkg/agent"
	"github.com/kKEo/owlcni/pkg/cni"
	"github.com/kKEo/owlcni/pkg/iface"
	"github.com/kKEo/owlcni/pkg/observe"
)

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println(buildinfo.String("owlcni-agent"))
		return
	}

	o := daemon.Options{Version: buildinfo.Version, RouteResync: 30 * time.Second, PodCIDRWait: 2 * time.Minute}
	mtu, _ := strconv.Atoi(os.Getenv("OWLCNI_MTU"))
	flag.StringVar(&o.Node, "node-name", env("OWLCNI_NODE_NAME", ""), "name of the node this agent runs on [OWLCNI_NODE_NAME]")
	flag.StringVar(&o.PluginSource, "plugin-source", env("OWLCNI_PLUGIN_SOURCE", "/opt/owlcni/bin/owlcni"), "plugin binary inside the agent's image [OWLCNI_PLUGIN_SOURCE]")
	flag.StringVar(&o.CNIBinDir, "cni-bin-dir", env("OWLCNI_CNI_BIN_DIR", "/opt/cni/bin"), "the node's CNI plugin directory [OWLCNI_CNI_BIN_DIR]")
	flag.StringVar(&o.CNIConfDir, "cni-conf-dir", env("OWLCNI_CNI_CONF_DIR", "/etc/cni/net.d"), "the node's CNI config directory [OWLCNI_CNI_CONF_DIR]")
	flag.StringVar(&o.Socket, "socket", env("OWLCNI_SOCKET", agent.DefaultSocket), "Unix socket for the plugin's calls [OWLCNI_SOCKET]")
	flag.StringVar(&o.DataDir, "data-dir", env("OWLCNI_DATA_DIR", cni.DefaultDataDir), "directory for leases and attachment records [OWLCNI_DATA_DIR]")
	flag.StringVar(&o.EventLog, "event-log", env(observe.EventLogEnv, observe.DefaultEventLog), "file the events are appended to [OWLCNI_EVENT_LOG]")
	flag.StringVar(&o.Bridge, "bridge", env("OWLCNI_BRIDGE", iface.DefaultBridge), "name of the node bridge [OWLCNI_BRIDGE]")
	flag.IntVar(&o.MTU, "mtu", mtu, "MTU of the bridge and the pods' interfaces, 0 for the default [OWLCNI_MTU]")
	flag.StringVar(&o.ClusterCIDR, "cluster-cidr", env("OWLCNI_CLUSTER_CIDR", ""), "pod range of the whole cluster, for example 10.244.0.0/16 [OWLCNI_CLUSTER_CIDR]")
	flag.StringVar(&o.Routing, "routing", env("OWLCNI_ROUTING", daemon.RoutingStatic), "how pods reach other nodes: static (plain routes) or vxlan (a tunnel) [OWLCNI_ROUTING]")
	flag.StringVar(&o.OTLPEndpoint, "otlp-endpoint", env("OWLCNI_OTLP_ENDPOINT", ""), "OTLP/HTTP trace collector, for example http://172.18.0.2:4318; empty for none [OWLCNI_OTLP_ENDPOINT]")
	flag.StringVar(&o.FailStep, "fail-step", env("OWLCNI_FAIL_STEP", ""), "lab switch: the step with this name fails on purpose [OWLCNI_FAIL_STEP]")
	flag.StringVar(&o.HTTPAddr, "http-addr", env("OWLCNI_HTTP_ADDR", ":9477"), "address for /metrics, /healthz and /state [OWLCNI_HTTP_ADDR]")
	flag.Parse()

	slog.Info(buildinfo.String("owlcni-agent"))
	if o.Node == "" {
		fatal("the agent does not know which node it runs on: set OWLCNI_NODE_NAME (the DaemonSet takes it from spec.nodeName, see deploy/owlcni.yaml)", nil)
	}
	cfg, err := rest.InClusterConfig()
	if err != nil {
		fatal("the agent found no Kubernetes credentials: it must run as a pod with a ServiceAccount (apply deploy/owlcni.yaml); it cannot be started by hand on a node", err)
	}
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		fatal("the Kubernetes client could not be set up from the pod's ServiceAccount", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := daemon.Run(ctx, client, o); err != nil {
		fatal(err.Error(), nil)
	}
}

// fatal logs what to do, with the raw error as a detail, and exits.
func fatal(msg string, err error) {
	if err != nil {
		slog.Error(msg, "error", err)
	} else {
		slog.Error(msg)
	}
	os.Exit(1)
}
