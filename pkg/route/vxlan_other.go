//go:build !linux

package route

import (
	"context"

	"github.com/kKEo/owlcni/pkg/observe"
)

// NewVXLAN returns a module that can do nothing: tunnels are a Linux matter.
// It exists so that the agent builds on a developer's Mac.
func NewVXLAN(cfg VXLANConfig) *VXLAN { return &VXLAN{Config: cfg} }

// Uplink is not available on this system.
func Uplink(string) (name string, mtu int, err error) { return "", 0, ErrUnsupported }

// RemoveVXLANDevice has nothing to remove on this system.
func RemoveVXLANDevice(context.Context, *observe.Recorder) error { return nil }
