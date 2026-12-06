package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// inProcessNode answers Info, Status after a wait of ten minutes, and Upgrade by counting its
// chunks; it keeps the fence the last call carried.
type inProcessNode struct {
	nodev1connect.UnimplementedNodeServiceHandler
	fence string
}

func (n *inProcessNode) Info(ctx context.Context, _ *nodev1.InfoRequest) (*nodev1.InfoResponse, error) {
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		n.fence = info.RequestHeader().Get(FenceHeader)
	}
	return &nodev1.InfoResponse{NodeName: "n1"}, nil
}

func (n *inProcessNode) Status(ctx context.Context, _ *nodev1.StatusRequest) (*nodev1.StatusResponse, error) {
	select {
	case <-time.After(10 * time.Minute):
		return &nodev1.StatusResponse{ConfigVersion: "v1"}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (n *inProcessNode) Upgrade(_ context.Context, stream nodev1connect.NodeServiceUpgradeServerStream) (*nodev1.UpgradeResponse, error) {
	chunks := 0
	for {
		req, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if req.GetChunk() != nil {
			chunks++
		}
	}
	if chunks != 3 {
		return nil, connect.NewError(connect.CodeInvalidArgument, "want 3 chunks")
	}
	return &nodev1.UpgradeResponse{Entry: "staged"}, nil
}

func TestInProcess(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		node := &inProcessNode{}
		server := connect.NewServer()
		nodev1connect.RegisterNodeServiceHandler(server, node)
		mux := http.NewServeMux()
		connecthttp.Mount(mux, server)
		conn := InProcess(mux)
		defer conn.Close()
		ctx := WithFence(t.Context(), Fence{Cluster: "lab", Generation: 4})

		info, err := conn.Info(ctx, &nodev1.InfoRequest{})
		if err != nil || info.NodeName != "n1" {
			t.Fatalf("Info: %v, %v", info, err)
		}
		if node.fence != "lab/4" {
			t.Errorf("the handler got the fence %q, want lab/4", node.fence)
		}

		stream, err := conn.Upgrade(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := stream.Send(&nodev1.UpgradeRequest{Message: &nodev1.UpgradeRequest_Header{Header: &nodev1.UpgradeHeader{}}}); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			if err := stream.Send(&nodev1.UpgradeRequest{Message: &nodev1.UpgradeRequest_Chunk{Chunk: &nodev1.ImageChunk{Data: []byte("x")}}}); err != nil {
				t.Fatal(err)
			}
		}
		resp, err := stream.CloseAndReceive()
		if err != nil || resp.Entry != "staged" {
			t.Fatalf("Upgrade: %v, %v", resp, err)
		}

		// An error answer arrives as the node's.
		if _, err := conn.Reboot(ctx, &nodev1.RebootRequest{}); connect.CodeOf(err) != connect.CodeUnimplemented || !FromNode(err) {
			t.Errorf("Reboot: %v, want the node's unimplemented", err)
		}

		// The handler's ten minutes pass in the bubble's time alone.
		start := time.Now()
		st, err := conn.Status(Unbounded(ctx), &nodev1.StatusRequest{})
		if err != nil || st.ConfigVersion != "v1" {
			t.Fatalf("Status: %v, %v", st, err)
		}
		if waited := time.Since(start); waited != 10*time.Minute {
			t.Errorf("Status took %v of the bubble's time, want 10m", waited)
		}
	})
}

// streamingNode answers a server stream with its header flushed and then nothing until its
// request ends.
type streamingNode struct{}

func (streamingNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	<-r.Context().Done()
}

// flushingNode flushes before it writes, which sends its header as net/http does, and then waits
// for its request to end.
type flushingNode struct{}

func (flushingNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.(http.Flusher).Flush()
	<-r.Context().Done()
}

// A read of a response whose handler stalls ends with the request; a handler's Flush sends its
// header.
func TestInProcessBodyEndsWithTheRequest(t *testing.T) {
	for name, h := range map[string]http.Handler{"written": streamingNode{}, "flushed": flushingNode{}} {
		t.Run(name, func(t *testing.T) {
			testwait.Bubble(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://chalkd/", nil)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := (handlerTransport{h: h}).RoundTrip(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				read := make(chan error, 1)
				go func() {
					_, err := io.ReadAll(resp.Body)
					read <- err
				}()
				// The read waits on the handler, which waits for the request's end.
				synctest.Wait()
				cancel()
				if err := <-read; !errors.Is(err, context.Canceled) {
					t.Errorf("read: %v, want the request's end", err)
				}
			})
		})
	}
}

// Closing a response's body ends the handler's request, as a server's when its client goes away,
// so an abandoned stream's handler returns.
func TestInProcessBodyCloseEndsTheHandler(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		done := make(chan struct{})
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(done)
			streamingNode{}.ServeHTTP(w, r)
		})
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://chalkd/", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := (handlerTransport{h: h}).RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		<-done
	})
}

// InProcessReaching asks reach before each request: while it refuses, a request fails unsent and
// does not reach the handler; once it allows, the same connection reaches the node again.
func TestInProcessReaching(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		node := &inProcessNode{}
		server := connect.NewServer()
		nodev1connect.RegisterNodeServiceHandler(server, node)
		mux := http.NewServeMux()
		connecthttp.Mount(mux, server)
		var refuse error
		conn := InProcessReaching(mux, func() error { return refuse })
		defer conn.Close()

		refuse = errors.New("reach n1: connection refused")
		ctx := WithFence(t.Context(), Fence{Cluster: "lab", Generation: 4})
		if _, err := conn.Info(ctx, &nodev1.InfoRequest{}); !NotSent(err) || FromNode(err) || node.fence != "" {
			t.Errorf("Info while refused: %v, want it unsent and the handler not reached", err)
		}
		refuse = nil
		if info, err := conn.Info(ctx, &nodev1.InfoRequest{}); err != nil || info.NodeName != "n1" {
			t.Errorf("Info once reached: %v, %v", info, err)
		}
	})
}
