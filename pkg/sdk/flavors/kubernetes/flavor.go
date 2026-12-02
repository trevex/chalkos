// Package kubernetes is the Kubernetes flavor's part in the SDK: the facts its images carry, the
// Addon documents it leaves to the control planes, the share it issues a node, the calls to a
// node's Kubernetes flavor, such as its bootstrap and its etcd membership, admin kubeconfigs, and
// the rotations of the Kubernetes CAs, the service-account key and the encryption key, and the
// revoked nodes they leave out.
package kubernetes

import (
	"errors"
	"fmt"
	"io/fs"
	"time"

	"google.golang.org/protobuf/types/known/anypb"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/flavor"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/kubernetes/translate"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/sdk/rotation"
)

// Flavor is the Kubernetes flavor.
type Flavor struct{}

var (
	_ sdkflavor.Flavor     = Flavor{}
	_ sdkflavor.ImageFacts = Flavor{}
	_ sdkflavor.Documents  = Flavor{}
	_ sdkflavor.Payloads   = Flavor{}
	_ sdkflavor.CAs        = Flavor{}

	_ rotation.Rotations = Flavor{}
	_ rotation.Revoking  = Flavor{}
)

// Name is the Kubernetes flavor's.
func (Flavor) Name() string { return flavor.Kubernetes }

// ContractFacts read the image's Kubernetes facts from its directory's facts/kubernetes.json;
// none when it does not exist or is empty.
func (Flavor) ContractFacts(read func(name string) ([]byte, error)) (*anypb.Any, error) {
	data, err := read(k8s.ContractFactsFile)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(data) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return k8s.FactsPayload(data)
}

// Target adds the translation of an image with the Kubernetes facts f, which config's cluster is
// built from.
func (Flavor) Target(f *anypb.Any, t *config.Target) (bool, error) {
	claimed, err := translate.Target(f, t)
	if err != nil {
		return true, fmt.Errorf("the image's Kubernetes facts: %w", err)
	}
	return claimed, nil
}

// NodeDocuments leaves the Addon documents to the control planes.
func (Flavor) NodeDocuments(docs []config.Document) []config.Document {
	return translate.NodeDocuments(docs)
}

// Payloads are the node's share, issued from the secrets for the type its Node document names;
// none for a node without one.
func (Flavor) Payloads(s clustersecrets.Secrets, node string, docs []config.Document, now time.Time) ([]*anypb.Any, error) {
	kind := translate.NodeType(docs)
	if kind == "" {
		return nil, nil
	}
	share, err := kpki.ShareFor(&s, kind, node, now)
	if err != nil {
		return nil, err
	}
	data, err := share.Encode()
	if err != nil {
		return nil, err
	}
	payload, err := kpki.Payload(data)
	if err != nil {
		return nil, err
	}
	return []*anypb.Any{payload}, nil
}
