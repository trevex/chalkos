package pki

import (
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
)

// secretsOf are the materials a node of the kind and name holds of k and the node CA, as a cut at
// now gives them and the node reads them back.
func secretsOf(t testing.TB, k *clustersecrets.KubernetesSecrets, nodeCA pki.CertKey, kind, node string, now time.Time) Secrets {
	t.Helper()
	s, err := ReadSecrets(materials.Reader(secretstest.KubernetesMaterials(t, *k, nodeCA, kind, node, now)))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// controlPlaneSecrets are a control plane's materials of k and the node CA.
func controlPlaneSecrets(t testing.TB, k *clustersecrets.KubernetesSecrets, nodeCA pki.CertKey) Secrets {
	t.Helper()
	return secretsOf(t, k, nodeCA, kubernetes.KindControlPlane, "cp1", now)
}

// workerSecrets are the worker node's materials of k, its kubelet's certificate issued at at.
func workerSecrets(t testing.TB, k *clustersecrets.KubernetesSecrets, node string, at time.Time) (Secrets, error) {
	t.Helper()
	return secretsOf(t, k, pki.CertKey{}, kubernetes.KindWorker, node, at), nil
}

// secretsFor are the materials of a node of the kind of the cluster lab of s.
func secretsFor(t testing.TB, s *clustersecrets.Secrets, kind, node string, at time.Time) (Secrets, error) {
	t.Helper()
	k, err := s.KubernetesOf("lab")
	if err != nil {
		return Secrets{}, err
	}
	return secretsOf(t, &k, secretstest.NodeCA(t, *s), kind, node, at), nil
}
