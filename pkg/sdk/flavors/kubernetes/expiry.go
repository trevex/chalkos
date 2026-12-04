package kubernetes

import (
	"github.com/trevex/chalkos/pkg/clustersecrets"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/sdk"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// CAs are the Kubernetes CAs, which the rotation of the Kubernetes CAs replaces together. Each is
// the CA presently issuing in its slot, not a certificate the rotation accepts besides it: that
// one is the CA the rotation is switching away from or has not switched every node to yet, which
// never outlives the rotation.
func (Flavor) CAs(s clustersecrets.Secrets, cluster string) ([]sdkflavor.Expiry, error) {
	k, err := s.KubernetesOf(cluster)
	if err != nil {
		return nil, err
	}
	var list []sdkflavor.Expiry
	for _, ca := range []struct{ name, cert string }{
		{kpki.NameKubernetesCA, k.CA.Certificate},
		{kpki.NameFrontProxyCA, k.FrontProxyCA.Certificate},
		{kpki.NameEtcdCA, k.EtcdCA.Certificate},
		{kpki.NameKubeletServingCA, k.KubeletServingCA.Certificate},
	} {
		e, err := sdk.NewExpiry(ca.name, clustersecrets.RotateKubernetesCA, ca.cert, pki.CAWarning)
		if err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	return list, nil
}
