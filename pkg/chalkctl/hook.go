package chalkctl

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/sdk"
)

// hookRun is the run every call of chalkctl node hook belongs to; its step names the call.
const hookRun = "chalkctl-node-hook"

// hookLogWait bounds how long node hook waits, after the answer, for the call's last journal line,
// which a replayed result never logs.
const hookLogWait = 5 * time.Second

type nodeHookFlags struct {
	node   nodeFlags
	args   []string
	staged bool
}

func (a *app) nodeHookCommand() *cobra.Command {
	var f nodeHookFlags
	cmd := a.command(&cobra.Command{
		Use:     "hook <node> <hook>",
		Short:   "Run one hook of a node's flavor",
		Long:    nodeHookLong,
		Example: nodeHookExample,
		Args:    cli.ExactArgs(2),
		// The node checks the role each hook declares.
		Annotations: flavor.Meta{Credentials: flavor.Reader}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.nodeHook(ctx, f, pos[0], pos[1]) })
	fs := cmd.Flags()
	f.node.RegisterClient(fs)
	f.node.RegisterRuns(fs)
	fs.StringArrayVar(&f.args, "arg", nil, "an argument of the hook as KEY=VALUE; a VALUE that parses as JSON, such as true, 3 or [\"a\"], is that value, any other a string (repeatable)")
	fs.BoolVar(&f.staged, "staged", false, "run the hook of the image staged in the node's inactive slot")
	return cmd
}

// nodeHook runs the hook on the node through HookService.Run and prints its journal lines and
// its answer. A write hook takes a fence first, as any command that changes a node does, and so
// does a staged hook, which the node admits fenced alone.
func (a *app) nodeHook(ctx context.Context, f nodeHookFlags, name, hookName string) error {
	args, err := hookArgs(f.args)
	if err != nil {
		return err
	}
	t, err := a.clientTarget(ctx, f.node, name)
	if err != nil {
		return err
	}
	var table *hook.Table
	if err := callNode(t, func(conn *client.Conn) error {
		contract := sdk.NodeContract
		if f.staged {
			contract = sdk.StagedContract
		}
		c, err := contract(ctx, conn, t.cluster.flavors, name)
		if err != nil {
			return err
		}
		if len(c.Hooks) == 0 {
			return fmt.Errorf("%s has no hooks: its image declares none", name)
		}
		table, err = hook.ParseTable(c.Hooks)
		return err
	}); err != nil {
		return err
	}
	_, schema, ok := table.Hook(hookName)
	if !ok {
		return fmt.Errorf("%s has no hook %s (it has: %s)", name, hookName, strings.Join(slices.Sorted(maps.Keys(table.Hooks)), ", "))
	}
	if f.staged || schema.Effect == hookv1.HookSchema_EFFECT_WRITE {
		var fz *fencing
		if ctx, fz, err = a.oneOff(ctx, t.nodes, f.node.NodeFlags, "node hook", name); err != nil {
			return err
		}
		defer fz.Close()
	}
	id := make([]byte, 8)
	rand.Read(id)
	callID := hex.EncodeToString(id)
	return callNode(t, func(conn *client.Conn) error {
		logCtx, stopLogs := context.WithCancel(ctx)
		defer stopLogs()
		logs := a.followHook(logCtx, conn, hookName, callID)
		resp, err := hookv1connect.NewHookServiceClient(conn.RPC()).Run(client.Unbounded(ctx), &hookv1.RunRequest{
			Hook: hookName, Run: hookRun, Step: fmt.Sprintf("node-hook/%s/%s/%s", name, hookName, callID),
			Target: name, Args: args, Attempt: 1, Staged: f.staged, CallId: callID,
		})
		select {
		case <-logs:
		case <-time.After(hookLogWait):
		}
		// The lines end before the answer is printed.
		stopLogs()
		<-logs
		if err != nil {
			// A failed hook's error carries its last log lines.
			return err
		}
		return a.printHookAnswer(name, hookName, resp)
	})
}

// hookArgs are the --arg values as the hook's arguments: JSON where a value parses as JSON, else
// the string.
func hookArgs(args []string) (*structpb.Struct, error) {
	m := map[string]any{}
	for _, a := range args {
		k, v, ok := strings.Cut(a, "=")
		if !ok || k == "" {
			return nil, cli.Usagef("--arg %q is no KEY=VALUE", a)
		}
		var value any
		if err := json.Unmarshal([]byte(v), &value); err != nil {
			value = v
		}
		m[k] = value
	}
	return structpb.NewStruct(m)
}

// followHook prints the journal lines of the call as "  HH:MM:SS <message>" until the line chalkd
// ends every call with, or until ctx ends, and then closes the channel it returns. The stream opens
// in the background: chalkd answers Logs only once the call has a line, which needs the call made,
// and journalctl starts at the boot's first line, so no line of the call is missed.
func (a *app) followHook(ctx context.Context, conn *client.Conn, hookName, callID string) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		stream, err := conn.Logs(ctx, &nodev1.LogsRequest{CallId: callID, Follow: true})
		if err != nil {
			return
		}
		for {
			msg, err := stream.Receive()
			if err != nil {
				return
			}
			at, text := journalLine(msg.Line)
			if strings.HasPrefix(text, hookName+" answered ") || strings.HasPrefix(text, hookName+" failed: ") {
				return
			}
			fmt.Fprintf(a.stdout, "  %s %s\n", at, text)
		}
	}()
	return done
}

// journalLine is the time of a line of journalctl's short-iso output, as HH:MM:SS, and its
// message.
func journalLine(line string) (string, string) {
	stamp, rest, _ := strings.Cut(line, " ")
	_, clock, _ := strings.Cut(stamp, "T")
	if len(clock) > 8 {
		clock = clock[:8]
	}
	if _, msg, ok := strings.Cut(rest, "]: "); ok {
		return clock, msg
	}
	return clock, rest
}

// printHookAnswer prints the node, the hook, its result without the enum's prefix and its
// message, with the retry's delay or the denial's reason, then its facts as indented JSON.
func (a *app) printHookAnswer(name, hookName string, resp *hookv1.RunResponse) error {
	result := strings.TrimPrefix(resp.Result.String(), "RESULT_")
	line := fmt.Sprintf("%s  %s  %s  %q", name, hookName, result, resp.Message)
	switch resp.Result {
	case hookv1.RunResponse_RESULT_RETRY:
		line += fmt.Sprintf(" (retry in %s)", resp.RetryAfter.AsDuration())
	case hookv1.RunResponse_RESULT_DENIED:
		line += " " + resp.Reason.GetDomain() + "/" + resp.Reason.GetReason()
	}
	fmt.Fprintln(a.stdout, line)
	if len(resp.Facts.GetFields()) > 0 {
		data, err := json.MarshalIndent(resp.Facts.AsMap(), "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "%s\n", data)
	}
	if resp.Result == hookv1.RunResponse_RESULT_DENIED {
		return cli.Status(1)
	}
	return nil
}
