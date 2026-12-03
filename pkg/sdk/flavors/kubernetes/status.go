package kubernetes

import (
	"context"

	"github.com/trevex/chalkos/pkg/client"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	kubernetesview "github.com/trevex/chalkos/pkg/statusview/flavors/kubernetes"
)

var _ sdkflavor.Status = Flavor{}

// ReadStatus reads the node's part in its cluster and the revoked nodes a control plane lists.
func (Flavor) ReadStatus(ctx context.Context, conn *client.Conn) (sdkflavor.Section, error) {
	k, err := Status(ctx, conn)
	if err != nil {
		return sdkflavor.Section{}, err
	}
	return sdkflavor.Section{Message: k, Problems: kubernetesview.Problems(k)}, nil
}
