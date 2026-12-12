//go:build !linux

package iface

import (
	"context"
	"net"

	"github.com/kKEo/owlcni/pkg/observe"
)

// Plumber is the Linux-only part of this package. On other systems it exists
// so that the project still builds and its unit tests run on a laptop; every
// call that would touch the network returns ErrUnsupported.
type Plumber struct {
	Records  Records
	Recorder *observe.Recorder
}

// New returns a Plumber that keeps its attachment records in dir.
func New(dir string) *Plumber { return &Plumber{Records: Records{Dir: dir}} }

// EnsureBridge is not available outside Linux.
func (p *Plumber) EnsureBridge(context.Context, string, *net.IPNet, int) (Link, error) {
	return Link{}, ErrUnsupported
}

// Attach is not available outside Linux.
func (p *Plumber) Attach(context.Context, Request) (*Attachment, error) {
	return nil, ErrUnsupported
}

// Detach is not available outside Linux.
func (p *Plumber) Detach(context.Context, string, string) error { return ErrUnsupported }

// Inspect is not available outside Linux.
func (p *Plumber) Inspect(context.Context, string, string, string) (*State, error) {
	return nil, ErrUnsupported
}

// Record returns the stored record of an attachment, or nil when there is none.
func (p *Plumber) Record(containerID, ifName string) (*Attachment, error) {
	return p.Records.Load(containerID, ifName)
}

// Attachments returns the record of every attachment on the node.
func (p *Plumber) Attachments() ([]*Attachment, error) { return p.Records.List() }
