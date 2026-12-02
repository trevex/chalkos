package chalkd

import (
	"context"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
)

// Contract returns what the running image was built for, its flavor, its schemas as files and its
// flavor's facts, so a client checks config against exactly what chalkd translates it for.
func (s *Server) Contract(_ context.Context, _ *nodev1.ContractRequest) (*nodev1.ContractResponse, error) {
	// The installer runs an image of its own: config is for the image it installs, which comes
	// with its contract.
	if s.Installer {
		return nil, rpc.Errorf(connect.CodeFailedPrecondition, "an installer has no image to configure; take the schemas from the image you install")
	}
	release := readOSRelease(s.Paths.OSRelease)
	resp := &nodev1.ContractResponse{
		Schemas:  s.Loader.Contract.Schemas.Files(),
		Image:    release["CHALKOS_IMAGE"],
		Platform: release["CHALKOS_PLATFORM"],
		Flavor:   s.Plugins.Flavor(),
	}
	var err error
	if resp.FlavorFacts, err = imageFacts(flavor.Hooks[flavor.ImageFacts](s.Plugins.Active()), flavor.ImageFacts.RunningFacts); err != nil {
		return nil, err
	}
	return resp, nil
}
