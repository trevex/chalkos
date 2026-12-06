package client

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"testing"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
)

// A token reads as cluster/generation, the cluster being the text before the last slash, and
// prints back the same.
func TestParseFence(t *testing.T) {
	for token, want := range map[string]Fence{
		"lab/43":    {Cluster: "lab", Generation: 43},
		"a/b/7":     {Cluster: "a/b", Generation: 7},
		"default/1": {Cluster: "default", Generation: 1},
	} {
		got, err := ParseFence(token)
		if err != nil || got != want {
			t.Errorf("ParseFence(%q) = %+v, %v; want %+v", token, got, err, want)
		}
		if got.String() != token {
			t.Errorf("%+v prints as %q, want %q", got, got.String(), token)
		}
	}
	for _, bad := range []string{"", "lab", "lab/", "/4", "lab/0", "lab/x", "lab/-1"} {
		if _, err := ParseFence(bad); err == nil {
			t.Errorf("ParseFence(%q) accepted it", bad)
		}
	}
}

// A call made with a fenced context sends the token and the executor in its headers; a call
// without one sends neither.
func TestCallsCarryTheFence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chalkd.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	headers := make(chan http.Header, 3)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers <- r.Header.Clone()
		http.Error(w, "not served", http.StatusNotFound)
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	conn := DialSocket(path)
	defer conn.Close()

	ctx := WithFence(context.Background(), Fence{Cluster: "lab", Generation: 43, Executor: "chalkctl/alice@x1"})
	conn.Info(ctx, &nodev1.InfoRequest{})
	if h := <-headers; h.Get(FenceHeader) != "lab/43" || h.Get(ExecutorHeader) != "chalkctl/alice@x1" {
		t.Errorf("fenced call sent %q and %q", h.Get(FenceHeader), h.Get(ExecutorHeader))
	}
	conn.Info(context.Background(), &nodev1.InfoRequest{})
	if h := <-headers; h.Get(FenceHeader) != "" || h.Get(ExecutorHeader) != "" {
		t.Errorf("unfenced call sent %q and %q", h.Get(FenceHeader), h.Get(ExecutorHeader))
	}
	// A streaming call, as Upgrade, carries them too.
	stream, err := conn.Upgrade(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stream.Send(&nodev1.UpgradeRequest{})
	stream.CloseAndReceive()
	if h := <-headers; h.Get(FenceHeader) != "lab/43" || h.Get(ExecutorHeader) != "chalkctl/alice@x1" {
		t.Errorf("fenced stream sent %q and %q", h.Get(FenceHeader), h.Get(ExecutorHeader))
	}
	if f, ok := FenceOf(ctx); !ok || f.Generation != 43 {
		t.Errorf("FenceOf = %+v, %v", f, ok)
	}
	// A Conn's fence goes with a call whose context carries none; the context's comes first.
	conn.SetFence(Fence{Cluster: "edge", Generation: 7, Executor: "chalkctl/alice@x1"})
	conn.Info(context.Background(), &nodev1.InfoRequest{})
	if h := <-headers; h.Get(FenceHeader) != "edge/7" {
		t.Errorf("a call of a fenced Conn sent %q", h.Get(FenceHeader))
	}
	conn.Info(ctx, &nodev1.InfoRequest{})
	if h := <-headers; h.Get(FenceHeader) != "lab/43" {
		t.Errorf("a fenced call of a fenced Conn sent %q", h.Get(FenceHeader))
	}
}
