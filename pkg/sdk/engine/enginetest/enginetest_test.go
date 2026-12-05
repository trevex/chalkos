package enginetest

import (
	"context"
	"slices"
	"testing"

	"connectrpc.com/connect/v2"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/reason"
	"github.com/trevex/chalkos/pkg/testwait"
)

type none = hook.None

func ok(name string) hook.Handler {
	return hook.Read(name, func(context.Context, hook.Call, none) hook.Result[none] { return hook.OK(none{}, "") })
}

func TestFakes(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		hooks := Table(t, "acmedb", ok("quorum"))
		c := New("lab", []byte(`{"apiVersion":"orchestration.chalkos.dev/v1alpha1","flavor":"acmedb"}`), hooks,
			&Node{Name: "db-1", Running: []byte{1}, Script: map[string][]string{"quorum": {"RETRY 2s", "OK"}}})
		ctx := client.WithFence(t.Context(), client.Fence{Cluster: "lab", Generation: 2})
		run := func() string {
			var resp *hookv1.RunResponse
			if err := c.Call(ctx, "db-1", func(conn *client.Conn) (err error) {
				resp, err = hookv1connect.NewHookServiceClient(conn.RPC()).Run(ctx, &hookv1.RunRequest{Hook: "quorum", Attempt: 1})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			return resp.Result.String()
		}
		if got := []string{run(), run(), run()}; !slices.Equal(got, []string{"RESULT_RETRY", "RESULT_OK", "RESULT_OK"}) {
			t.Errorf("answers %v, want RETRY, OK, OK", got)
		}

		var contract *nodev1.ContractResponse
		var st *nodev1.StatusResponse
		err := c.Call(ctx, "db-1", func(conn *client.Conn) error {
			var err error
			if contract, err = conn.Contract(ctx, &nodev1.ContractRequest{}); err != nil {
				return err
			}
			c.Nodes["db-1"].Staged = []byte{2}
			if _, err := conn.ActivateImage(ctx, &nodev1.ActivateImageRequest{RootHash: []byte{2}}); err != nil {
				return err
			}
			if _, err := conn.Reboot(ctx, &nodev1.RebootRequest{}); err != nil {
				return err
			}
			st, err = conn.Status(ctx, &nodev1.StatusRequest{})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if string(contract.Hooks) != string(hooks) || contract.DescriptorDigest == "" {
			t.Errorf("the contract serves hooks %q and digest %q", contract.Hooks, contract.DescriptorDigest)
		}
		if string(st.Boot.Running.RootHash) != "\x02" || st.Boot.BootId != "1" {
			t.Errorf("after the reboot it runs %x in boot %s, want 02 in boot 1", st.Boot.Running.RootHash, st.Boot.BootId)
		}

		stale := client.WithFence(t.Context(), client.Fence{Cluster: "lab", Generation: 1})
		err = c.Call(stale, "db-1", func(conn *client.Conn) error {
			_, err := conn.Reboot(stale, &nodev1.RebootRequest{})
			return err
		})
		if !client.IsReason(err, reason.StaleFence) {
			t.Errorf("a stale fence's reboot: %v, want STALE_FENCE", err)
		}
	})
}

// A node runs the bundle of the image it boots into, and the hooks of its own table; one that is
// Down is not reached by Dial either.
func TestFakeNodesOwnBundles(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		hooks := Table(t, "acmedb", ok("quorum"))
		own := Table(t, "acmedb", ok("own"))
		staged := []byte(`{"apiVersion":"orchestration.chalkos.dev/v1alpha1","flavor":"acmedb","holdNote":"fenced"}`)
		c := New("lab", []byte(`{"apiVersion":"orchestration.chalkos.dev/v1alpha1","flavor":"acmedb"}`), hooks,
			&Node{Name: "db-1", Running: []byte{1}, Staged: []byte{2}, Active: true, StagedOrchestration: staged, StagedHooks: own},
			&Node{Name: "db-2", Running: []byte{1}, Down: true})
		ctx := client.WithFence(t.Context(), client.Fence{Cluster: "lab", Generation: 2})
		var contract *nodev1.ContractResponse
		var resp *hookv1.RunResponse
		err := c.Call(ctx, "db-1", func(conn *client.Conn) error {
			if _, err := conn.Reboot(ctx, &nodev1.RebootRequest{}); err != nil {
				return err
			}
			var err error
			if contract, err = conn.Contract(ctx, &nodev1.ContractRequest{}); err != nil {
				return err
			}
			resp, err = hookv1connect.NewHookServiceClient(conn.RPC()).Run(ctx, &hookv1.RunRequest{Hook: "own", Attempt: 1})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if string(contract.Orchestration) != string(staged) || string(contract.Hooks) != string(own) || resp.Result != hookv1.RunResponse_RESULT_OK {
			t.Errorf("after the reboot it serves %s and answers %v", contract.Orchestration, resp.Result)
		}
		if _, err := c.Dial(ctx, "db-2"); connect.CodeOf(err) != connect.CodeUnavailable {
			t.Errorf("Dial of a node that is down: %v", err)
		}
	})
}
