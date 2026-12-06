package kubernetes

import (
	"io"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	kubernetesview "github.com/trevex/chalkos/pkg/statusview/flavors/kubernetes"
)

var _ flavor.StatusWriter = (*Plugin)(nil)

// WriteStatus writes the node's part in its cluster and the retired names a control plane lists.
func (*Plugin) WriteStatus(w io.Writer, s sdkflavor.Section) error {
	return kubernetesview.Write(w, s.Message.(*kubernetesv1.StatusResponse))
}
