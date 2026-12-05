package sdk

import (
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/pki"
)

// Expiries reports the OS CA, the node CA and each target of x509-ca materials, a group once at
// its earliest CA, with the renewal window of each.
func TestExpiriesOfEveryTarget(t *testing.T) {
	s := secretstest.Kubernetes(t, "lab", time.Now())
	// The etcd CA expires first of the group.
	etcd, err := pki.NewCAFor("etcd-ca", nil, 2*365*24*time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s.Clusters["lab"].Materials["etcdCA"].Current = clustersecrets.Value{Certificate: etcd.Certificate, Key: etcd.Key}
	got, err := Expiries(s, "lab", secretstest.KubernetesDeclarations())
	if err != nil {
		t.Fatal(err)
	}
	cert := func(pem string) (time.Time, time.Time) {
		c, err := pki.ParseCertificate([]byte(pem))
		if err != nil {
			t.Fatal(err)
		}
		return c.NotAfter, pki.RenewAt(c)
	}
	want := []struct {
		target clustersecrets.Target
		cert   string
	}{
		{clustersecrets.Target{Name: "os-ca"}, s.OSCA.Certificate},
		{clustersecrets.Target{Cluster: "lab", Name: "node-ca"}, secretstest.NodeCA(t, s).Certificate},
		{clustersecrets.Target{Cluster: "lab", Name: "cas"}, etcd.Certificate},
	}
	if len(got) != len(want) {
		t.Fatalf("Expiries = %+v", got)
	}
	for i, w := range want {
		notAfter, renewAt := cert(w.cert)
		if got[i].Target != w.target || !got[i].NotAfter.Equal(notAfter) || !got[i].RenewAt.Equal(renewAt) {
			t.Errorf("Expiries[%d] = %+v, want %v until %v from %v", i, got[i], w.target, notAfter, renewAt)
		}
	}
	if got[0].Due(time.Now()) || !got[0].Due(got[0].RenewAt) {
		t.Error("the OS CA's rotation is due outside its window")
	}
}
