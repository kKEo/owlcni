package iface

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Records keeps one JSON file per attachment in a directory. The file name is
// the host veth name, which is unique per (container ID, interface name).
type Records struct {
	Dir string
}

func (r Records) path(containerID, ifName string) string {
	return filepath.Join(r.Dir, HostVethName(containerID, ifName)+".json")
}

// Save writes the record of an attachment, replacing an older one.
func (r Records) Save(a *Attachment) error {
	if err := os.MkdirAll(r.Dir, 0o755); err != nil {
		return fmt.Errorf("create record directory %s (is the plugin running as root?): %w", r.Dir, err)
	}
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return fmt.Errorf("encode attachment record: %w", err)
	}
	p := r.path(a.ContainerID, a.IfName)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write attachment record %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, p); err != nil {
		return fmt.Errorf("write attachment record %s: %w", p, err)
	}
	return nil
}

// Load returns the record of an attachment, or nil when there is none.
func (r Records) Load(containerID, ifName string) (*Attachment, error) {
	return r.load(r.path(containerID, ifName))
}

func (r Records) load(p string) (*Attachment, error) {
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read attachment record %s: %w", p, err)
	}
	a := &Attachment{}
	if err := json.Unmarshal(data, a); err != nil {
		return nil, fmt.Errorf("attachment record %s is not valid JSON; delete it if its pod is gone: %w", p, err)
	}
	return a, nil
}

// Delete removes the record of an attachment. A missing record is not an error.
func (r Records) Delete(containerID, ifName string) error {
	p := r.path(containerID, ifName)
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove attachment record %s: %w", p, err)
	}
	return nil
}

// List returns every record, ordered by host interface name.
func (r Records) List() ([]*Attachment, error) {
	entries, err := os.ReadDir(r.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read record directory %s: %w", r.Dir, err)
	}
	var out []*Attachment
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		a, err := r.load(filepath.Join(r.Dir, e.Name()))
		if err != nil {
			return nil, err
		}
		if a != nil {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host.Name < out[j].Host.Name })
	return out, nil
}
