package console

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/client"
)

// Client is what the console asks chalkd for. Tests pass a fake.
type Client interface {
	Info(ctx context.Context) (*nodev1.InfoResponse, error)
	Status(ctx context.Context) (*nodev1.StatusResponse, error)
	Disks(ctx context.Context) (*nodev1.DisksResponse, error)
	// Diagnostic runs one of the image's diagnostics and returns what it printed on standard
	// output. A run that does not exit 0 fails with its standard error.
	Diagnostic(ctx context.Context, name string, args map[string]string) ([]byte, error)
	// Logs streams the journal of the current boot, or of unit, from its last replayLines entries,
	// and calls line for each entry, until ctx ends or the stream fails.
	Logs(ctx context.Context, unit string, line func(string)) error
	// Reboot and Shutdown act at once, even while a change of the node runs: the operator confirmed
	// that the node goes down at once.
	Reboot(ctx context.Context) error
	Shutdown(ctx context.Context) error
	// RollbackImage rolls the node back to the image of rootHash and reboots it.
	RollbackImage(ctx context.Context, rootHash []byte) (*nodev1.RollbackImageResponse, error)
	RollbackConfig(ctx context.Context, version string) (*nodev1.RollbackConfigResponse, error)
	// ClearFence removes the node's fencing token, also one the node cannot read, so calls
	// without a token are admitted again.
	ClearFence(ctx context.Context) error
	// Contract reads the contract of the image the node runs, whose descriptor names its
	// flavor's status hooks.
	Contract(ctx context.Context) (*nodev1.ContractResponse, error)
	// Hook runs a read hook of the image's flavor without arguments and returns its facts. An
	// answer other than OK is an error with the hook's message.
	Hook(ctx context.Context, name string) (map[string]any, error)
}

// NewClient is the Client of the node conn reaches.
func NewClient(conn *client.Conn) Client {
	return nodeClient{node: conn.NodeServiceClient, hooks: hookv1connect.NewHookServiceClient(conn.RPC())}
}

type nodeClient struct {
	node  nodev1connect.NodeServiceClient
	hooks hookv1connect.HookServiceClient
}

func (c nodeClient) Contract(ctx context.Context) (*nodev1.ContractResponse, error) {
	return c.node.Contract(ctx, &nodev1.ContractRequest{})
}

func (c nodeClient) Hook(ctx context.Context, name string) (map[string]any, error) {
	resp, err := c.hooks.Run(ctx, &hookv1.RunRequest{Hook: name, Run: "console", Step: "console/" + name, Attempt: 1})
	if err != nil {
		return nil, err
	}
	if resp.GetResult() != hookv1.RunResponse_RESULT_OK {
		return nil, fmt.Errorf("%s answered %s: %s", name, resp.GetResult(), resp.GetMessage())
	}
	return resp.GetFacts().AsMap(), nil
}

func (c nodeClient) Info(ctx context.Context) (*nodev1.InfoResponse, error) {
	return c.node.Info(ctx, &nodev1.InfoRequest{})
}

func (c nodeClient) Status(ctx context.Context) (*nodev1.StatusResponse, error) {
	return c.node.Status(ctx, &nodev1.StatusRequest{})
}

func (c nodeClient) Disks(ctx context.Context) (*nodev1.DisksResponse, error) {
	return c.node.Disks(ctx, &nodev1.DisksRequest{})
}

func (c nodeClient) Reboot(ctx context.Context) error {
	_, err := c.node.Reboot(ctx, &nodev1.RebootRequest{Force: true})
	return err
}

func (c nodeClient) Shutdown(ctx context.Context) error {
	_, err := c.node.Shutdown(ctx, &nodev1.ShutdownRequest{Force: true})
	return err
}

func (c nodeClient) RollbackImage(ctx context.Context, rootHash []byte) (*nodev1.RollbackImageResponse, error) {
	return c.node.RollbackImage(ctx, &nodev1.RollbackImageRequest{RootHash: rootHash, Reboot: true})
}

func (c nodeClient) RollbackConfig(ctx context.Context, version string) (*nodev1.RollbackConfigResponse, error) {
	return c.node.RollbackConfig(ctx, &nodev1.RollbackConfigRequest{Version: version})
}

func (c nodeClient) ClearFence(ctx context.Context) error {
	_, err := c.node.Fence(ctx, &nodev1.FenceRequest{Clear: true})
	return err
}

func (c nodeClient) Diagnostic(ctx context.Context, name string, args map[string]string) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	exit, err := client.RunDiagnostic(ctx, c.node, name, args, &stdout, &stderr)
	if err != nil {
		return nil, err
	}
	switch {
	case exit == nil:
		return nil, fmt.Errorf("diagnostic %s ended without an exit", name)
	case exit.Stopped != "":
		return nil, fmt.Errorf("diagnostic %s stopped (%s): %s", name, exit.Stopped, strings.TrimSpace(stderr.String()))
	case exit.Code != 0:
		return nil, fmt.Errorf("diagnostic %s: exit %d: %s", name, exit.Code, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func (c nodeClient) Logs(ctx context.Context, unit string, line func(string)) error {
	stream, err := c.node.Logs(ctx, &nodev1.LogsRequest{Unit: unit, Follow: true, Lines: replayLines})
	if err != nil {
		return err
	}
	defer stream.Close()
	for {
		msg, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		line(msg.Line)
	}
}
