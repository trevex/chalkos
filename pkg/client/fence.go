package client

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"connectrpc.com/connect/v2"
)

// FenceHeader carries a call's fencing token, as "lab/43"; ExecutorHeader names who sent it, as
// "chalkctl/alice@x1#3f9a", which tells two executors of the same generation apart: a node
// admits a token equal to its own only from the executor it stored with it.
const (
	FenceHeader    = "Chalkos-Fence"
	ExecutorHeader = "Chalkos-Executor"
)

// Fence is a fencing token: the cluster its executor runs and its generation, a higher one being
// newer, with the executor that sends it. A node refuses calls that change it with a token older
// than the newest it accepted, so a run another executor took over stops at its next call.
type Fence struct {
	Cluster    string
	Generation uint64
	Executor   string
}

// String is the token as FenceHeader carries it: cluster/generation.
func (f Fence) String() string { return f.Cluster + "/" + strconv.FormatUint(f.Generation, 10) }

// ParseFence reads a token as String writes it. The cluster is the text before the last slash and
// the generation a number of 1 or more.
func ParseFence(token string) (Fence, error) {
	i := strings.LastIndexByte(token, '/')
	if i <= 0 {
		return Fence{}, fmt.Errorf("fencing token %q is not CLUSTER/GENERATION", token)
	}
	gen, err := strconv.ParseUint(token[i+1:], 10, 64)
	if err != nil || gen == 0 {
		return Fence{}, fmt.Errorf("fencing token %q has no generation of 1 or more", token)
	}
	return Fence{Cluster: token[:i], Generation: gen}, nil
}

type fenceKey struct{}

// WithFence is ctx whose calls carry f: every call a Conn makes with it, or with a context derived
// from it, sends the token and the executor in their headers. A node ignores them on calls that
// change nothing.
func WithFence(ctx context.Context, f Fence) context.Context {
	return context.WithValue(ctx, fenceKey{}, f)
}

// FenceOf is the fence ctx carries; false without one.
func FenceOf(ctx context.Context) (Fence, bool) {
	f, ok := ctx.Value(fenceKey{}).(Fence)
	return f, ok
}

// SetFence has every call of the connection whose context carries no fence carry f, as for a
// caller that runs functions on connections to nodes of several clusters, each with a token of
// its own cluster.
func (c *Conn) SetFence(f Fence) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fence = &f
}

// fenced sets the headers of the fence a call's context carries, else of the Conn's.
func (c *Conn) fenced(next connect.ClientFunc) connect.ClientFunc {
	return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
		f, ok := FenceOf(ctx)
		if !ok {
			c.mu.Lock()
			if c.fence != nil {
				f, ok = *c.fence, true
			}
			c.mu.Unlock()
		}
		if ok {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				info.RequestHeader().Set(FenceHeader, f.String())
				if f.Executor != "" {
					info.RequestHeader().Set(ExecutorHeader, f.Executor)
				}
			}
		}
		return next(ctx, spec)
	}
}
