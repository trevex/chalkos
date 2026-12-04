// Package kubernetes is the Kubernetes flavor's part in the SDK: the facts its images carry, the
// Addon documents it leaves to the control planes, the share it issues a node, the calls to a
// node's Kubernetes flavor, such as its bootstrap and its etcd membership, admin kubeconfigs, and
// the rotations of the Kubernetes CAs, the service-account key and the encryption key, and the
// revoked nodes they leave out.
package kubernetes

import (
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/kubernetes/translate"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes/kubefacts"
	"github.com/trevex/chalkos/pkg/sdk/rotation"
)

// Flavor is the Kubernetes flavor. Its name and image facts are kubefacts.Flavor's, which chalkd
// links alone.
type Flavor struct{ kubefacts.Flavor }

var (
	_ sdkflavor.Flavor     = Flavor{}
	_ sdkflavor.ImageFacts = Flavor{}
	_ sdkflavor.Documents  = Flavor{}
	_ sdkflavor.CAs        = Flavor{}

	_ rotation.Rotations = Flavor{}
)

// NodeDocuments leaves the Addon documents to the control planes.
func (Flavor) NodeDocuments(docs []config.Document) []config.Document {
	return translate.NodeDocuments(docs)
}
