package chalkd

import (
	"context"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
)

// UpdateTrust gives the node a newer trust bundle without a config delivery.
func (s *Server) UpdateTrust(ctx context.Context, req *nodev1.UpdateTrustRequest) (*nodev1.UpdateTrustResponse, error) {
	return nil, connect.Errorf(connect.CodeUnimplemented, "UpdateTrust is not served yet")
}
