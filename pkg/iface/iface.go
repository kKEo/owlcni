package iface

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"time"
)

const (
	// DefaultBridge is the name of the node bridge every pod is attached to.
	DefaultBridge = "owl0"
	// DefaultMTU is the MTU of the bridge and of both veth ends.
	DefaultMTU = 1500
	// DefaultDir is where the record of each attachment is kept on a node.
	DefaultDir = "/var/lib/owlcni/ifaces"
)

// ErrExists means the pod's network namespace already has an interface with
// the requested name. The CNI spec wants ADD to fail in that case.
var ErrExists = errors.New("interface already exists in the pod's network namespace")

// ErrUnsupported is returned by every operation on a system other than Linux.
var ErrUnsupported = errors.New("pod networking needs Linux: run this on a lab node, or use `make test-netns`")

// Link is one network interface as the CNI result describes it.
type Link struct {
	Name string `json:"name"`
	MAC  string `json:"mac,omitempty"`
	// Sandbox is the network namespace path for an interface inside a pod,
	// and empty for an interface on the node.
	Sandbox string `json:"sandbox,omitempty"`
}

// Request says what Attach must build.
type Request struct {
	ContainerID string
	IfName      string     // name of the interface inside the pod, normally eth0
	Netns       string     // path of the pod's network namespace
	Bridge      string     // node bridge to attach to
	Address     *net.IPNet // the pod's address with the subnet's mask
	Gateway     net.IP     // the bridge's address; the pod's default route points to it
	MTU         int
}

// Attachment is what Attach built. It is returned to the caller for the CNI
// result and kept as a JSON file, so that CHECK and owlctl can compare the
// node's live state with what OwlCNI meant to create.
type Attachment struct {
	ContainerID string    `json:"container_id"`
	IfName      string    `json:"ifname"`
	Netns       string    `json:"netns"`
	Bridge      Link      `json:"bridge"`
	Host        Link      `json:"host"`
	Pod         Link      `json:"pod"`
	Address     string    `json:"address"` // CIDR form, for example 10.244.1.2/24
	Gateway     string    `json:"gateway"`
	MTU         int       `json:"mtu"`
	Time        time.Time `json:"time"`
}

// State is what Inspect found on the node right now.
type State struct {
	HostVeth       string   `json:"host_veth"`
	HostExists     bool     `json:"host_exists"`
	HostUp         bool     `json:"host_up"`
	HostMaster     string   `json:"host_master,omitempty"` // bridge the host end is plugged into
	NetnsExists    bool     `json:"netns_exists"`
	PodExists      bool     `json:"pod_exists"`
	PodUp          bool     `json:"pod_up"`
	PodMAC         string   `json:"pod_mac,omitempty"`
	PodAddresses   []string `json:"pod_addresses,omitempty"`
	DefaultGateway string   `json:"default_gateway,omitempty"`
}

// LinkState is how one interface looks at one moment. Steps record it before
// and after they change something, so an event shows the difference, for
// example "eth0: down, no address" becoming "eth0: up, 10.244.1.5/24".
type LinkState struct {
	Name      string   `json:"name"`
	Exists    bool     `json:"exists"`
	Up        bool     `json:"up,omitempty"`
	MAC       string   `json:"mac,omitempty"`
	MTU       int      `json:"mtu,omitempty"`
	Master    string   `json:"master,omitempty"` // bridge the interface is plugged into
	Addresses []string `json:"addresses,omitempty"`
	Routes    []string `json:"routes,omitempty"` // routes that leave through the interface
}

// HostVethName returns the name of the node's end of the veth pair for an
// attachment. It is derived from the container ID and the interface name, so
// DEL can find the interface again without any stored state. Linux limits
// interface names to 15 characters: "owl" plus 11 hex digits is 14.
func HostVethName(containerID, ifName string) string {
	sum := sha256.Sum256([]byte(containerID + "/" + ifName))
	return "owl" + hex.EncodeToString(sum[:])[:11]
}

// BridgeMAC returns the MAC address the node bridge gets: 0a:58 followed by
// the four bytes of its IPv4 address. 0a marks the address as locally
// administered, so it cannot clash with a real network card.
func BridgeMAC(gateway net.IP) net.HardwareAddr {
	ip := gateway.To4()
	if ip == nil {
		return nil
	}
	return net.HardwareAddr{0x0a, 0x58, ip[0], ip[1], ip[2], ip[3]}
}

// Verify compares a record with the live state and returns one sentence per
// difference. An empty result means the attachment is as OwlCNI left it.
func Verify(rec *Attachment, st *State) []string {
	var diffs []string
	if !st.HostExists {
		diffs = append(diffs, fmt.Sprintf("host interface %s is missing", rec.Host.Name))
	} else {
		if !st.HostUp {
			diffs = append(diffs, fmt.Sprintf("host interface %s is down", rec.Host.Name))
		}
		if st.HostMaster != rec.Bridge.Name {
			diffs = append(diffs, fmt.Sprintf("host interface %s is attached to %q, expected bridge %s",
				rec.Host.Name, st.HostMaster, rec.Bridge.Name))
		}
	}
	if !st.NetnsExists {
		return append(diffs, fmt.Sprintf("network namespace %s is gone", rec.Netns))
	}
	if !st.PodExists {
		return append(diffs, fmt.Sprintf("interface %s is missing in the pod", rec.IfName))
	}
	if !st.PodUp {
		diffs = append(diffs, fmt.Sprintf("interface %s in the pod is down", rec.IfName))
	}
	if rec.Pod.MAC != "" && st.PodMAC != rec.Pod.MAC {
		diffs = append(diffs, fmt.Sprintf("interface %s has MAC %s, expected %s", rec.IfName, st.PodMAC, rec.Pod.MAC))
	}
	found := false
	for _, a := range st.PodAddresses {
		if a == rec.Address {
			found = true
		}
	}
	if !found {
		diffs = append(diffs, fmt.Sprintf("interface %s has addresses %v, expected %s", rec.IfName, st.PodAddresses, rec.Address))
	}
	if st.DefaultGateway != rec.Gateway {
		diffs = append(diffs, fmt.Sprintf("the pod's default route goes via %q, expected %s", st.DefaultGateway, rec.Gateway))
	}
	return diffs
}
