// Package sock is how the chalktest agent and the fixture's thin hooks talk: one JSON request
// and one JSON answer per connection to the agent's Unix socket.
package sock

import (
	"context"
	"encoding/json"
	"errors"
	"net"
)

// Path is the agent's socket.
const Path = "/run/chalktest/agent.sock"

// Port is where the agent serves node peers with mTLS.
const Port = "50100"

// The requests' operations.
const (
	// OpStatus asks for the agent's Status.
	OpStatus = "status"
	// OpDial has the agent dial another node's agent with the node's certificate.
	OpDial = "dial"
)

// Request is what a hook asks the agent.
type Request struct {
	Op string `json:"op"`
	// Address is the host and port OpDial dials.
	Address string `json:"address,omitempty"`
}

// Status is the agent's state.
type Status struct {
	// Node is the common name of the node certificate the agent was granted; empty without one.
	Node string `json:"node"`
	// Reloads counts the reloads since the agent started.
	Reloads int `json:"reloads"`
	// Manifests are the names of the Manifest documents granted to the agent, as credentials.
	Manifests []string `json:"manifests"`
	// Facts is the output chalktest-facts, decoded; null before it is rendered.
	Facts any `json:"facts"`
}

// Dial is what OpDial found: the peer node's name, as its agent answered it.
type Dial struct {
	Peer string `json:"peer"`
}

// answer is the agent's reply: an error, or the result of the request.
type answer struct {
	Error  string          `json:"error,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

// Ask sends req to the agent at path and decodes its result into out.
func Ask(ctx context.Context, path string, req Request, out any) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return err
	}
	var a answer
	if err := json.NewDecoder(conn).Decode(&a); err != nil {
		return err
	}
	if a.Error != "" {
		return errors.New(a.Error)
	}
	return json.Unmarshal(a.Result, out)
}

// Serve answers one connection's request with handle.
func Serve(conn net.Conn, handle func(Request) (any, error)) error {
	defer conn.Close()
	var req Request
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		return err
	}
	var a answer
	result, err := handle(req)
	if err == nil {
		a.Result, err = json.Marshal(result)
	}
	if err != nil {
		a.Error = err.Error()
	}
	return json.NewEncoder(conn).Encode(a)
}
