package chalkd

import (
	"context"
	"log"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkd/rpc"
)

// UpdateTrust gives the node a newer trust bundle without a config delivery, as an urgent
// revocation needs: the node takes it as a delivery's trust, keeping the newer of each list and the
// higher generation, and closes the connections its lists now refuse. Like a trust-only delivery it
// keeps the node issuer the node's materials hold. An older bundle stores nothing new; the answer
// gives what the node holds.
func (s *Server) UpdateTrust(ctx context.Context, req *nodev1.UpdateTrustRequest) (*nodev1.UpdateTrustResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.muBy.hold("a trust update")()
	if err := rpc.FenceStill(ctx); err != nil {
		return nil, err
	}
	if req.Trust == nil {
		return nil, rpc.Errorf(connect.CodeInvalidArgument, "the request carries no trust bundle")
	}
	if s.Certificate == nil {
		return nil, rpc.Errorf(connect.CodeFailedPrecondition, "the node serves no node certificate the cluster CAs would verify")
	}
	if err := s.checkHeldNodeIssuer(req.Trust); err != nil {
		return nil, err
	}
	if err := s.Certificate.ReplaceTrust(req.Trust, peerOf(ctx)...); err != nil {
		return nil, err
	}
	st := s.Certificate.TrustState()
	log.Printf("trust of cluster %s at generation %d: revocations v%d, retired v%d", st.GetCluster(), st.GetGeneration(),
		st.GetRevocationsVersion(), st.GetRetiredVersion())
	return &nodev1.UpdateTrustResponse{State: st, Closed: s.closeRefused()}, nil
}

// closeRefused closes the connections of the peers the node's lists now refuse.
func (s *Server) closeRefused() []string {
	if s.CloseRefused == nil || s.Certificate == nil {
		return nil
	}
	return s.CloseRefused(s.Certificate.CheckRevoked)
}
