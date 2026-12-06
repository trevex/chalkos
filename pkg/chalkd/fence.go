package chalkd

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkd/rpc"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/fencefile"
	"github.com/chalkos-dev/chalkos/pkg/reason"
)

// fenceAt is when the node accepted the token f holds, as messages and metadata give it.
func fenceAt(f *fencefile.Record) string { return f.Accepted.UTC().Format(time.RFC3339) }

// fenceProto is f as Status and Fence answer it.
func fenceProto(f *fencefile.Record) *nodev1.Fence {
	return &nodev1.Fence{Cluster: f.Cluster, Generation: f.Generation, Accepted: timestamppb.New(f.Accepted), Executor: f.Executor}
}

// fenceFile is the node's fence file on STATE.
func (s *Server) fenceFile() string { return filepath.Join(s.Paths.StateDir, fencefile.Path) }

// newFenceRecord is the fence file's record of the token f, accepted at now.
func newFenceRecord(f client.Fence, now time.Time) fencefile.Record {
	return fencefile.Record{Cluster: f.Cluster, Generation: f.Generation, Accepted: now.UTC().Truncate(time.Second), Executor: f.Executor}
}

// staleFence refuses a call with the token f, older than stored.
func (s *Server) staleFence(f client.Fence, stored *fencefile.Record) error {
	return rpc.ReasonWith(connect.CodeFailedPrecondition, reason.StaleFence,
		map[string]string{"fence": f.String(), "accepted": stored.Token(), "acceptedAt": fenceAt(stored)},
		"fence %s is older than %s, which %s accepted at %s", f, stored.Token(), s.nodeName(), fenceAt(stored))
}

// heldFence refuses a call with the token f, equal to stored but sent by another executor, or by
// a call that names none: two executors that took the same generation do not both pass.
func (s *Server) heldFence(f client.Fence, stored *fencefile.Record) error {
	return rpc.ReasonWith(connect.CodeFailedPrecondition, reason.StaleFence,
		map[string]string{"fence": f.String(), "accepted": stored.Token(), "acceptedAt": fenceAt(stored)},
		"fence %s is held by %s, which %s accepted at %s; take a newer one", f, cmp.Or(stored.Executor, "an unnamed executor"), s.nodeName(), fenceAt(stored))
}

// fenceRequired refuses a call without a token while the node holds stored.
func (s *Server) fenceRequired(stored *fencefile.Record) error {
	return rpc.ReasonWith(connect.CodeFailedPrecondition, reason.FenceRequired,
		map[string]string{"accepted": stored.Token(), "acceptedAt": fenceAt(stored)},
		"%s accepted fence %s at %s; a change needs a fence of %s or newer, which chalkctl takes for every command and other clients take with NodeService.Fence",
		s.nodeName(), stored.Token(), fenceAt(stored), stored.Token())
}

// readFence reads the fence file; nil without one. A file that cannot be read refuses every fenced
// call until the console clears it or, on an image that turns the console's actions off, until the
// node is reinstalled.
func (s *Server) readFence() (*fencefile.Record, error) {
	f, err := fencefile.Read(s.Paths.StateDir)
	if err != nil {
		if !s.ConsoleActions {
			return nil, rpc.Errorf(connect.CodeFailedPrecondition, "read the fence: %w; %s refuses every change until it is reinstalled from the installer, as its image turns off the console's action that removes %s", err, s.nodeName(), s.fenceFile())
		}
		return nil, rpc.Errorf(connect.CodeFailedPrecondition, "read the fence: %w; %s refuses every change until the console's \"Clear the fence\" action removes %s", err, s.nodeName(), s.fenceFile())
	}
	return f, nil
}

// admitFence admits a call that changes the node with the token of its header, "" without one,
// and stores a newer token, synced, before the call runs: a node that holds no fence admits a
// call without one, an older token is refused with reason.StaleFence, and a missing one, once the
// node holds one, with reason.FenceRequired. A token equal to the stored one passes only from the
// executor the node stored with it; from another executor, or from a call that names none, it is
// refused with reason.StaleFence too. A token that cannot be stored refuses the call. It returns
// the token the call was admitted with and its executor, zero without one, for fenceStill.
// Generations alone order tokens: a newer token of another cluster replaces the stored one,
// cluster and all.
func (s *Server) admitFence(token, executor string) (client.Fence, error) {
	s.fenceMu.Lock()
	defer s.fenceMu.Unlock()
	stored, err := s.readFence()
	if err != nil {
		return client.Fence{}, err
	}
	s.fence = stored
	if token == "" {
		if stored == nil {
			return client.Fence{}, nil
		}
		return client.Fence{}, s.fenceRequired(stored)
	}
	f, err := client.ParseFence(token)
	if err != nil {
		return client.Fence{}, rpc.Errorf(connect.CodeInvalidArgument, "the %s header: %w", client.FenceHeader, err)
	}
	f.Executor = executor
	switch {
	case stored != nil && f.Generation < stored.Generation:
		return client.Fence{}, s.staleFence(f, stored)
	case stored != nil && f.Generation == stored.Generation:
		if executor == "" || executor != stored.Executor {
			return client.Fence{}, s.heldFence(f, stored)
		}
		return f, nil
	}
	r := newFenceRecord(f, time.Now())
	if err := fencefile.Write(s.Paths.StateDir, r); err != nil {
		// The write may fail after the rename, with the new token in place: the call is refused
		// all the same, and later calls find the token raised, which refuses more, never less. A
		// file that cannot be read now keeps the token read before.
		if r, err := fencefile.Read(s.Paths.StateDir); err == nil && r != nil {
			s.fence = r
		}
		return client.Fence{}, rpc.Errorf(connect.CodeInternal, "store fence %s in %s on STATE: %w", f, fencefile.Path, err)
	}
	s.fence = &r
	return f, nil
}

// fenceStill refuses a call admitted with the token admitted, zero without one, once the node
// accepted a newer token, or another executor now holds the same one, as after the console
// cleared the fence, as admitFence would refuse it now. The authorizer gives it to the call as
// rpc.FenceStill. A call that waited while the console cleared the fence passes, and its token is
// not stored again: the node holds no fence until the next call with a token.
func (s *Server) fenceStill(admitted client.Fence) error {
	s.fenceMu.Lock()
	defer s.fenceMu.Unlock()
	switch cur := s.fence; {
	case cur == nil || cur.Generation < admitted.Generation:
		return nil
	case admitted.Generation == 0:
		return s.fenceRequired(cur)
	case cur.Generation == admitted.Generation:
		if cur.Executor != admitted.Executor {
			return s.heldFence(admitted, cur)
		}
		return nil
	default:
		return s.staleFence(admitted, cur)
	}
}

// clearFence removes the node's fence, also one it cannot read, so calls without a token are
// admitted again. Only the console clears it.
func (s *Server) clearFence() error {
	s.fenceMu.Lock()
	defer s.fenceMu.Unlock()
	if err := os.Remove(s.fenceFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return rpc.Errorf(connect.CodeInternal, "clear the fence: %w", err)
	}
	if s.fence != nil {
		log.Printf("the console cleared the fence %s", s.fence.Token())
	} else {
		log.Printf("the console cleared the fence")
	}
	s.fence = nil
	return nil
}

// fenceStatus is the fence Status reports; nil until the node accepted one.
func (s *Server) fenceStatus() (*nodev1.Fence, error) {
	s.fenceMu.Lock()
	defer s.fenceMu.Unlock()
	f, err := s.readFence()
	if err != nil || f == nil {
		return nil, err
	}
	return fenceProto(f), nil
}

// Fence answers with the fence the node holds: the authorizer admitted, and stored, the call's
// token before Fence runs. With clear, only on the console, it removes the fence instead. A clear
// over the network is refused here, after the authorizer admitted it, so its token, when newer,
// raises the fence before the refusal.
func (s *Server) Fence(ctx context.Context, req *nodev1.FenceRequest) (*nodev1.FenceResponse, error) {
	if req.Clear {
		if !onConsole(ctx) {
			return nil, rpc.Errorf(connect.CodePermissionDenied, "only the console on %s's screen clears its fence", s.nodeName())
		}
		return &nodev1.FenceResponse{}, s.clearFence()
	}
	f, err := s.fenceStatus()
	if err != nil {
		return nil, err
	}
	return &nodev1.FenceResponse{Fence: f}, nil
}

// callFence is the token and the executor of a call's headers; empty without them.
func callFence(ctx context.Context) (token, executor string) {
	info, ok := connect.CallInfoForServerContext(ctx)
	if !ok {
		return "", ""
	}
	return info.RequestHeader().Get(client.FenceHeader), info.RequestHeader().Get(client.ExecutorHeader)
}

// installFence is the fence an install writes to the new STATE, from the installing call's
// token, so the installed node refuses older executors from its first boot; nil without a token.
func installFence(ctx context.Context) (*fencefile.Record, error) {
	token, executor := callFence(ctx)
	if token == "" {
		return nil, nil
	}
	f, err := client.ParseFence(token)
	if err != nil {
		return nil, rpc.Errorf(connect.CodeInvalidArgument, "the %s header: %w", client.FenceHeader, err)
	}
	f.Executor = executor
	r := newFenceRecord(f, time.Now())
	return &r, nil
}
