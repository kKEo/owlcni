package cni

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"github.com/containernetworking/cni/pkg/types"

	"github.com/kKEo/owlcni/pkg/iface"
	"github.com/kKEo/owlcni/pkg/observe"
)

// DefaultDataDir is where OwlCNI keeps its state on a node: leases in
// ipam/, attachment records in ifaces/.
const DefaultDataDir = "/var/lib/owlcni"

// NetConf is the request the runtime writes to the plugin's stdin: OwlCNI's
// own object from the "plugins" list of the conflist, plus the keys the
// runtime adds (cniVersion, name, prevResult, ...; see SPEC.md, Section 3).
//
// Unknown keys are passed through by the runtime untouched, which is how a
// plugin gets its own settings. OwlCNI's settings are the fields below.
type NetConf struct {
	types.PluginConf

	// AgentSocket is the Unix socket of the OwlCNI agent on this node. When
	// it is set, the plugin hands every call to the agent. When it is empty,
	// the plugin does the work itself, which is how cnitool runs it.
	AgentSocket string `json:"agentSocket,omitempty"`
	// LogFile is where the call log is written. Empty means DefaultCallLog.
	LogFile string `json:"logFile,omitempty"`
	// Subnet is the range pod addresses come from on this node, for example
	// 10.244.1.0/24. Each node needs its own range. The lab fills it in from
	// the node's PodCIDR: the agent writes it into the config.
	Subnet string `json:"subnet,omitempty"`
	// Bridge is the name of the node bridge. Empty means iface.DefaultBridge.
	Bridge string `json:"bridge,omitempty"`
	// MTU of the bridge and the veth pairs. Zero means iface.DefaultMTU.
	MTU int `json:"mtu,omitempty"`
	// DataDir is where leases and attachment records are kept. Empty means
	// DefaultDataDir.
	DataDir string `json:"dataDir,omitempty"`
	// OTLPEndpoint is the base URL of an OTLP/HTTP trace collector such as
	// Jaeger, for example "http://172.18.0.2:4318". Empty means: traces are
	// not exported. Events are written either way.
	OTLPEndpoint string `json:"otlpEndpoint,omitempty"`
	// EventFile is where events are written. Empty means
	// observe.DefaultEventLog.
	EventFile string `json:"eventFile,omitempty"`
	// FailStep names one step, for example "iface.pod.route", that fails on
	// purpose. It is a switch for the lab: see what a failure looks like.
	FailStep string `json:"failStep,omitempty"`
}

// EventLog picks the event log file: environment first, then config, then
// the default.
func (c *NetConf) EventLog() string {
	if p := os.Getenv(observe.EventLogEnv); p != "" {
		return p
	}
	if c.EventFile != "" {
		return c.EventFile
	}
	return observe.DefaultEventLog
}

// PodSubnet returns the parsed "subnet" key, or CNI error 7 that says how to
// set it.
func (c *NetConf) PodSubnet() (*net.IPNet, *types.Error) {
	where := "the owlcni entry in /etc/cni/net.d/" + ConfigFileName
	if c.Subnet == "" {
		return nil, types.NewError(types.ErrInvalidNetworkConfig,
			"owlcni has no pod address range: add \"subnet\" (the node's PodCIDR, for example \"10.244.1.0/24\") to "+where+
				"; in the lab, `make lab-install` writes it for you",
			"")
	}
	ip, subnet, err := net.ParseCIDR(c.Subnet)
	if err != nil || ip.To4() == nil {
		return nil, types.NewError(types.ErrInvalidNetworkConfig,
			fmt.Sprintf("owlcni cannot use subnet %q: set \"subnet\" to an IPv4 range in CIDR form, for example \"10.244.1.0/24\", in %s", c.Subnet, where),
			fmt.Sprint(err))
	}
	return subnet, nil
}

// BridgeName returns the node bridge to use.
func (c *NetConf) BridgeName() string {
	if c.Bridge == "" {
		return iface.DefaultBridge
	}
	return c.Bridge
}

// IPAMDir returns the directory that holds the leases.
func (c *NetConf) IPAMDir() string { return filepath.Join(c.dataDir(), "ipam") }

// IfaceDir returns the directory that holds the attachment records.
func (c *NetConf) IfaceDir() string { return filepath.Join(c.dataDir(), "ifaces") }

func (c *NetConf) dataDir() string {
	if c.DataDir == "" {
		return DefaultDataDir
	}
	return c.DataDir
}

// ParseConfig decodes the stdin of a CNI call.
//
// It returns CNI error code 6 when the bytes are not JSON and code 7 when the
// config is JSON but cannot be used. Both messages say what to fix.
func ParseConfig(stdin []byte) (*NetConf, *types.Error) {
	conf := &NetConf{}
	if err := json.Unmarshal(stdin, conf); err != nil {
		return nil, types.NewError(types.ErrDecodingFailure,
			"owlcni could not read its network config: fix the JSON of the owlcni entry in /etc/cni/net.d/"+ConfigFileName,
			err.Error())
	}
	if conf.CNIVersion != "" && !Supports(conf.CNIVersion) {
		return nil, types.NewError(types.ErrInvalidNetworkConfig,
			fmt.Sprintf("owlcni does not support cniVersion %q: set cniVersion to one of %v in /etc/cni/net.d/%s",
				conf.CNIVersion, SupportedVersions, ConfigFileName),
			"")
	}
	return conf, nil
}

// confEntry is OwlCNI's object in the "plugins" list of a conflist. It is
// written out field by field: NetConf embeds the library's PluginConf, whose
// own JSON encoder would leave OwlCNI's keys out.
type confEntry struct {
	CNIVersion  string `json:"cniVersion,omitempty"`
	Name        string `json:"name,omitempty"`
	Type        string `json:"type"`
	AgentSocket string `json:"agentSocket,omitempty"`
	Subnet      string `json:"subnet,omitempty"`
	Bridge      string `json:"bridge,omitempty"`
	MTU         int    `json:"mtu,omitempty"`
	DataDir     string `json:"dataDir,omitempty"`
	LogFile     string `json:"logFile,omitempty"`
	OTLP        string `json:"otlpEndpoint,omitempty"`
	EventFile   string `json:"eventFile,omitempty"`
	FailStep    string `json:"failStep,omitempty"`
}

func entryOf(plugin NetConf) confEntry {
	return confEntry{
		Type:        PluginType,
		AgentSocket: plugin.AgentSocket,
		Subnet:      plugin.Subnet,
		Bridge:      plugin.Bridge,
		MTU:         plugin.MTU,
		DataDir:     plugin.DataDir,
		LogFile:     plugin.LogFile,
		OTLP:        plugin.OTLPEndpoint,
		EventFile:   plugin.EventFile,
		FailStep:    plugin.FailStep,
	}
}

// Conflist returns the content of /etc/cni/net.d/10-owlcni.conflist for a
// node: a network named NetworkName with OwlCNI as its only plugin. The
// agent writes it once it is ready to serve; that file appearing is what
// makes the runtime report the node's network as ready.
func Conflist(plugin NetConf) ([]byte, error) {
	list := struct {
		CNIVersion string      `json:"cniVersion"`
		Name       string      `json:"name"`
		Plugins    []confEntry `json:"plugins"`
	}{SpecVersion, NetworkName, []confEntry{entryOf(plugin)}}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Stdin returns the config the runtime writes to the plugin's stdin for the
// network Conflist describes: the plugin's entry with the list's cniVersion
// and name copied in (SPEC.md, Section 3, "Deriving execution configuration").
func Stdin(plugin NetConf) ([]byte, error) {
	e := entryOf(plugin)
	e.CNIVersion, e.Name = SpecVersion, NetworkName
	return json.Marshal(e)
}
