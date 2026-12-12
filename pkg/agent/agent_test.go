package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/containernetworking/cni/pkg/types"
)

type echo struct{}

func (echo) Handle(_ context.Context, req Request) Response {
	if req.Verb == "DEL" {
		return Response{Error: types.NewError(102, "no", "details")}
	}
	return Response{Stdout: req.Verb + " " + req.ContainerID + " " + req.Stdin, TraceID: "abc"}
}

// socketPath returns a short path: Unix socket paths are limited to about
// 100 bytes, and the test's temporary directory can be longer on macOS.
func socketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "owl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "run", "agent.sock")
}

func TestCallGoesThroughTheSocket(t *testing.T) {
	socket := socketPath(t)
	l, err := Listen(socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, l, echo{}) }()

	c := Client{Socket: socket, Timeout: 5 * time.Second}
	resp, err := c.Call(context.Background(), Request{Verb: "ADD", ContainerID: "c1", Stdin: `{"a":1}`})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Stdout != `ADD c1 {"a":1}` || resp.TraceID != "abc" || resp.Error != nil {
		t.Errorf("response = %+v", resp)
	}

	resp, err = c.Call(context.Background(), Request{Verb: "DEL"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Error == nil || resp.Error.Code != 102 || resp.Error.Msg != "no" || resp.Error.Details != "details" {
		t.Errorf("the CNI error did not survive the wire: %+v", resp.Error)
	}

	if info, err := os.Stat(socket); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("socket mode = %v, %v; want 0600", info.Mode().Perm(), err)
	}

	if info, err := os.Stat(filepath.Dir(socket)); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("socket directory mode = %v, %v; want 0700", info.Mode().Perm(), err)
	}

	cancel()
	if err := <-served; err != nil {
		t.Errorf("Serve returned %v after cancel", err)
	}
}

func TestListenReplacesAStaleSocket(t *testing.T) {
	socket := socketPath(t)
	l1, err := Listen(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l1.Close() }()
	l2, err := Listen(socket)
	if err != nil {
		t.Fatalf("second Listen: %v", err)
	}
	_ = l2.Close()
}

func TestNoAgentIsErrUnreachable(t *testing.T) {
	_, err := Client{Socket: socketPath(t), Timeout: time.Second}.Call(context.Background(), Request{Verb: "STATUS"})
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v, want ErrUnreachable", err)
	}
}
