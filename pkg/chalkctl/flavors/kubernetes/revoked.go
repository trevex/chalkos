package kubernetes

import (
	"fmt"
	"time"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
)

var _ flavor.CutoffWarning = (*Plugin)(nil)

// kubeletClientLeaf is the leaf of the node's kubelet client certificate in the materials
// declarations.
const kubeletClientLeaf = "kubeletClient"

// CutoffWarning says that the API server keeps accepting the node's kubelet client certificates
// issued before the cutoff: they name the node, not the revocation list, so only their expiry or a
// rotation of the Kubernetes CAs ends them. Leaves are not stored, so the latest one's expiry is
// unknown; the warning gives its upper bound, the cutoff plus the leaf's declared lifetime, or
// pki.LeafValidity when the declarations give none.
func (*Plugin) CutoffWarning(cluster, name string, cutoff time.Time, d *materials.Declarations) string {
	lifetime := pki.LeafValidity
	if d != nil {
		if l, ok := d.Leaves[kubeletClientLeaf]; ok {
			if v, err := materials.ParseLifetime(l.Lifetime); err == nil {
				lifetime = v
			}
		}
	}
	return fmt.Sprintf("a time cutoff can't block kubelet client certificates by name; %s's kubelet client certificates issued before the cutoff stay valid at the API server until they expire (at most %s). If %s may be compromised, rotate the Kubernetes CAs: chalkctl rotate %s",
		name, cutoff.Add(lifetime).UTC().Format(time.RFC3339), name, k8s.CAsTarget(cluster))
}
