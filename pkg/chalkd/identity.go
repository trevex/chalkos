package chalkd

import (
	"encoding/json"

	"connectrpc.com/connect/v2"

	"github.com/chalkos-dev/chalkos/pkg/chalkd/rpc"
	"github.com/chalkos-dev/chalkos/pkg/identity"
	"github.com/chalkos-dev/chalkos/pkg/storage"
)

// delivered is an identity as it arrives, with what chalkd reads from it.
type delivered struct {
	data    []byte
	section storage.Section
}

// parseIdentity reads an identity and checks its storage section.
func (s *Server) parseIdentity(data string) (delivered, error) {
	var id identity.Identity
	if err := json.Unmarshal([]byte(data), &id); err != nil {
		return delivered{}, rpc.Errorf(connect.CodeInvalidArgument, "parse the identity: %w", err)
	}
	if _, ok := id.Storage.Disks[storage.SystemDisk]; !ok {
		return delivered{}, rpc.Errorf(connect.CodeInvalidArgument, "the identity's storage section has no system disk")
	}
	if err := id.Storage.Validate(); err != nil {
		return delivered{}, rpc.Errorf(connect.CodeInvalidArgument, "%w", err)
	}
	return delivered{data: []byte(data), section: id.Storage}, nil
}
