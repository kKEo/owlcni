package daemon

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/kKEo/owlcni/pkg/cni"
)

// writeAtomic writes data to path so that a reader sees the old file or the
// new one, never half of it: it writes a temporary file next to path and
// renames it over. The runtime reads the config and starts the plugin
// binary at any moment, also while the agent is installing them.
func writeAtomic(path string, mode os.FileMode, write func(io.Writer) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".owlcni-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // does nothing after the rename
	if err := write(tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// InstallPlugin copies the plugin binary from the agent's image into the
// node's CNI binary directory, where the runtime looks for it by the "type"
// of the config. It returns the installed path.
func InstallPlugin(source, binDir string) (string, error) {
	dst := filepath.Join(binDir, cni.PluginType)
	src, err := os.Open(source) // #nosec G304 -- the path is the agent's own flag
	if err != nil {
		return "", fmt.Errorf("open the plugin binary in the agent's image: %w", err)
	}
	defer func() { _ = src.Close() }()
	// #nosec G302 -- a program: the runtime must be able to execute it.
	err = writeAtomic(dst, 0o755, func(w io.Writer) error {
		_, err := io.Copy(w, src)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("install the plugin binary as %s: %w", dst, err)
	}
	return dst, nil
}

// InstallConfig writes the CNI config into the node's config directory and
// returns its path.
func InstallConfig(confDir string, plugin cni.NetConf) (string, error) {
	data, err := cni.Conflist(plugin)
	if err != nil {
		return "", err
	}
	dst := filepath.Join(confDir, cni.ConfigFileName)
	err = writeAtomic(dst, 0o644, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("write the CNI config %s: %w", dst, err)
	}
	return dst, nil
}
