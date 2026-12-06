package chalkd

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// Zero lines starts from the whole boot, also when following, which journalctl otherwise starts
// from its last ten entries.
func TestJournalArgs(t *testing.T) {
	base := []string{"--boot", "--no-pager", "--output=short-iso"}
	for _, tc := range []struct {
		req  *nodev1.LogsRequest
		want []string
	}{
		{&nodev1.LogsRequest{}, base},
		{&nodev1.LogsRequest{Unit: "u", Lines: 5}, append(slices.Clone(base), "--lines=5", "--unit=u")},
		{&nodev1.LogsRequest{Follow: true}, append(slices.Clone(base), "--no-tail", "--follow")},
		{&nodev1.LogsRequest{Follow: true, Lines: 100}, append(slices.Clone(base), "--lines=100", "--follow")},
		{&nodev1.LogsRequest{Unit: "u", CallId: "7f3a91c2", Follow: true}, append(slices.Clone(base), "--no-tail", "CHALKOS_CALL_ID=7f3a91c2", "--follow")},
	} {
		if got := journalArgs(tc.req); !slices.Equal(got, tc.want) {
			t.Errorf("journalArgs(%v) = %q, want %q", tc.req, got, tc.want)
		}
	}
}

// A call ID that is not 8 to 32 lower-case hex digits is refused before journalctl runs.
func TestLogsRefusesABadCallID(t *testing.T) {
	c := newCreds(t)
	s, _ := newTestServer(t, normal, vda)
	s.Journal = func(context.Context, *nodev1.LogsRequest) (io.ReadCloser, error) {
		t.Error("journalctl ran")
		return io.NopCloser(strings.NewReader("")), nil
	}
	conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleReader])
	for _, id := range []string{"7F3A91C2", "7f3a", "7f3a91c2 --all", strings.Repeat("a", 33)} {
		stream, err := conn.Logs(context.Background(), &nodev1.LogsRequest{CallId: id})
		if err == nil {
			_, err = stream.Receive()
		}
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%q: %v", id, err)
		}
	}
}
