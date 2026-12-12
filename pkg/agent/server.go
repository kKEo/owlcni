package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Listen opens the agent's socket. A socket file left behind by an agent
// that was killed is replaced: only one agent runs per node.
func Listen(socket string) (net.Listener, error) {
	// The directory is for root only. That closes the moment between
	// creating the socket and restricting it below, and it holds even when
	// somebody else (the kubelet, for a hostPath volume) made the directory.
	dir := filepath.Dir(socket)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create socket directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("restrict socket directory %s: %w", dir, err)
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove old socket %s: %w", socket, err)
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", socket, err)
	}
	// The plugin runs as root, like the runtime. Nobody else may ask the
	// agent to rewire pods.
	if err := os.Chmod(socket, 0o600); err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("restrict socket %s: %w", socket, err)
	}
	return l, nil
}

// Serve answers CNI calls on l with h until ctx is cancelled. Calls that are
// under way then get a few seconds to finish: a pod with half of its network
// is worse than a slow shutdown.
func Serve(ctx context.Context, l net.Listener, h Handler) error {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+Path, func(w http.ResponseWriter, r *http.Request) {
		var req Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "the request is not a JSON CNI request: "+err.Error(), http.StatusBadRequest)
			return
		}
		// Not r.Context(): a plugin that gives up waiting must not stop an
		// ADD half-way. The call runs to its end and cleans up after itself.
		resp := h.Handle(context.WithoutCancel(r.Context()), req)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(stop); err != nil {
			return fmt.Errorf("stop the socket server: %w", err)
		}
		return nil
	}
}
