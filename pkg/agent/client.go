package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// ErrUnreachable means nothing answered on the agent's socket: the agent is
// not running on this node, or it is still starting.
var ErrUnreachable = errors.New("the OwlCNI agent does not answer")

// DefaultTimeout is how long the plugin waits for the agent's answer. The
// kubelet gives a sandbox about four minutes; an ADD takes milliseconds.
const DefaultTimeout = 60 * time.Second

// Client sends CNI calls to the agent on a node.
type Client struct {
	Socket  string
	Timeout time.Duration
}

// Call sends one request and waits for the answer. The error is
// ErrUnreachable when the socket cannot be reached at all; a CNI error of
// the call itself is in Response.Error.
func (c Client) Call(ctx context.Context, req Request) (Response, error) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	httpc := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", c.Socket)
		},
	}}
	defer httpc.CloseIdleConnections()

	// The host name is a placeholder: the connection goes to the socket.
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://owlcni-agent"+Path, bytes.NewReader(body))
	if err != nil {
		return Response{}, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	hresp, err := httpc.Do(hreq)
	if err != nil {
		var opErr *net.OpError
		if errors.As(err, &opErr) && opErr.Op == "dial" {
			return Response{}, fmt.Errorf("%w on %s: %v", ErrUnreachable, c.Socket, err)
		}
		return Response{}, fmt.Errorf("the OwlCNI agent did not finish the call on %s: %w", c.Socket, err)
	}
	defer func() { _ = hresp.Body.Close() }()
	data, err := io.ReadAll(hresp.Body)
	if err != nil {
		return Response{}, fmt.Errorf("read the agent's answer: %w", err)
	}
	if hresp.StatusCode != http.StatusOK {
		return Response{}, fmt.Errorf("the OwlCNI agent refused the call (HTTP %d): %s", hresp.StatusCode, bytes.TrimSpace(data))
	}
	var resp Response
	if err := json.Unmarshal(data, &resp); err != nil {
		return Response{}, fmt.Errorf("the agent's answer is not JSON: %w", err)
	}
	return resp, nil
}
