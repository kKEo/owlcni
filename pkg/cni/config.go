package cni

import (
	"encoding/json"
	"fmt"

	"github.com/containernetworking/cni/pkg/types"
)

// NetConf is the request the runtime writes to the plugin's stdin: OwlCNI's
// own object from the "plugins" list of the conflist, plus the keys the
// runtime adds (cniVersion, name, prevResult, ...; see SPEC.md, Section 3).
//
// Unknown keys are passed through by the runtime untouched, which is how a
// plugin gets its own settings. OwlCNI's settings are the fields below.
type NetConf struct {
	types.PluginConf

	// LogFile is where the call log is written. Empty means DefaultCallLog.
	LogFile string `json:"logFile,omitempty"`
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
