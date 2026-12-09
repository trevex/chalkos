package materials_test

import (
	"crypto/x509"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
)

var (
	controlPlane = sdkmaterials.Node{Name: "cp1", Role: sdkflavor.Role{Names: []string{"controlplane"}, Coordinator: true}}
	worker       = sdkmaterials.Node{Name: "w1", Role: sdkflavor.Role{Names: []string{"worker"}}}
)

func names(ms *nodev1.Materials) []string {
	var out []string
	for _, m := range ms.GetMaterials() {
		out = append(out, m.Name)
	}
	return out
}

func find(t *testing.T, ms *nodev1.Materials, name string) *nodev1.Material {
	t.Helper()
	for _, m := range ms.GetMaterials() {
		if m.Name == name {
			return m
		}
	}
	t.Fatalf("no material %s among %q", name, names(ms))
	return nil
}

func TestCutForACoordinator(t *testing.T) {
	now := time.Now()
	s := secretstest.Cluster(t, "lab", now)
	got, err := sdkmaterials.Cut(s, secretstest.Declarations(), controlPlane, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ca", "encryptionKey", "nodeIssuer", "proxyCA", "servingCA", "storeCA", "tokenKey"}
	if !slices.Equal(names(got), want) || got.Cluster != "lab" || got.StoreVersion != s.StoreVersion {
		t.Fatalf("Cut = %s %d %q, want lab %d %q", got.Cluster, got.StoreVersion, names(got), s.StoreVersion, want)
	}
	for _, name := range []string{"ca", "nodeIssuer", "proxyCA", "servingCA", "storeCA"} {
		f, err := materials.FilesOf(find(t, got, name))
		if err != nil || len(f.Cert) == 0 || len(f.Key) == 0 {
			t.Errorf("%s: %v, %v", name, f, err)
		}
	}
	if sa := find(t, got, "tokenKey"); !strings.Contains(string(sa.Current), "PRIVATE KEY") {
		t.Errorf("tokenKey holds no private key")
	}
	if enc := find(t, got, "encryptionKey"); len(enc.Current) != 32 || !strings.HasPrefix(enc.CurrentName, "chalkos-") {
		t.Errorf("encryptionKey = %d bytes named %q", len(enc.Current), enc.CurrentName)
	}
}

func TestCutForAWorker(t *testing.T) {
	now := time.Now()
	s := secretstest.Cluster(t, "lab", now)
	got, err := sdkmaterials.Cut(s, secretstest.Declarations(), worker, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ca", "client", "servingCA"}; !slices.Equal(names(got), want) {
		t.Fatalf("Cut = %q, want %q", names(got), want)
	}
	for _, m := range got.Materials {
		if m.Type != "leaf" && strings.Contains(string(m.Current), "PRIVATE KEY") {
			t.Errorf("%s holds a key", m.Name)
		}
	}
	f, err := materials.FilesOf(find(t, got, "client"))
	if err != nil {
		t.Fatal(err)
	}
	cert, err := pki.ParseCertificate(f.Cert)
	if err != nil {
		t.Fatal(err)
	}
	if cert.Subject.CommonName != "node:w1" || !slices.Equal(cert.Subject.Organization, []string{"nodes"}) ||
		!slices.Equal(cert.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}) || cert.NotAfter.Sub(cert.NotBefore) < 364*24*time.Hour {
		t.Errorf("client = %s %q %v, %s", cert.Subject.CommonName, cert.Subject.Organization, cert.ExtKeyUsage, cert.NotAfter.Sub(cert.NotBefore))
	}
	ca, _ := pki.ParseCertificate([]byte(s.Materials["ca"].Current.Certificate))
	if err := cert.CheckSignatureFrom(ca); err != nil {
		t.Errorf("client is not issued by ca: %v", err)
	}
}

func TestCutAcceptedValues(t *testing.T) {
	now := time.Now()
	s := secretstest.Cluster(t, "lab", now)
	for _, name := range []string{"ca", "tokenKey", "encryptionKey"} {
		m := s.Materials[name]
		switch m.Type {
		case materials.X509CA:
			m.Accepted = []clustersecrets.Value{{Certificate: m.Current.Certificate}}
		case materials.SigningKey:
			m.Accepted = []clustersecrets.Value{{PublicKey: "-----BEGIN PUBLIC KEY-----\nMAA=\n-----END PUBLIC KEY-----\n"}}
		case materials.NamedSymmetricKey:
			m.Accepted = []clustersecrets.Value{{Name: "chalkos", Key: m.Current.Key}}
		}
	}
	got, err := sdkmaterials.Cut(s, secretstest.Declarations(), controlPlane, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ca", "tokenKey", "encryptionKey"} {
		if len(find(t, got, name).Accepted) != 1 {
			t.Errorf("%s carries %d accepted values, want 1", name, len(find(t, got, name).Accepted))
		}
	}
	f, err := materials.FilesOf(find(t, got, "encryptionKey"))
	if err != nil {
		t.Fatal(err)
	}
	if keys, err := f.AcceptedKeys(); err != nil || len(keys) != 1 || keys[0].Name != "chalkos" || len(keys[0].Key) != 32 {
		t.Errorf("accepted keys = %+v, %v", keys, err)
	}
}

func acmedbSync(t *testing.T, d *materials.Declarations) clustersecrets.Secrets {
	t.Helper()
	s := acmedbSecrets(t)
	if _, err := s.Sync(d, time.Now()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCutEvaluatesLeafSANs(t *testing.T) {
	d := acmedb()
	d.Leaves = map[string]materials.LeafSpec{"replication": {
		From: "replicationCA", Subject: materials.Subject{CommonName: "node.name"}, DNSNames: "[node.name]",
		IPAddresses: "node.addresses", Usages: []string{"server", "client"}, Lifetime: "90d",
	}}
	d.Shares = []materials.Share{{To: "role.voter", Trust: []string{"replicationCA"}, Key: []string{"clusterToken"}, Leaves: []string{"replication"}}}
	s := acmedbSync(t, d)
	n := sdkmaterials.Node{Name: "db1", Addresses: []string{"10.0.0.5"}, Role: sdkflavor.Role{Names: []string{"voter"}}}
	got, err := sdkmaterials.Cut(s, d, n, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"clusterToken", "replication", "replicationCA"}; !slices.Equal(names(got), want) {
		t.Fatalf("Cut = %q, want %q", names(got), want)
	}
	f, err := materials.FilesOf(find(t, got, "replication"))
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := pki.ParseCertificate(f.Cert)
	if cert.Subject.CommonName != "db1" || !slices.Equal(cert.DNSNames, []string{"db1"}) || len(cert.IPAddresses) != 1 || cert.IPAddresses[0].String() != "10.0.0.5" {
		t.Errorf("replication = %s %q %v", cert.Subject.CommonName, cert.DNSNames, cert.IPAddresses)
	}
}

func TestCutGivesARoleTheNodeLacksFalse(t *testing.T) {
	d := acmedb()
	d.Shares = []materials.Share{{To: "role.voter", Key: []string{"clusterToken"}}}
	s := acmedbSync(t, d)
	got, err := sdkmaterials.Cut(s, d, worker, time.Now())
	if err != nil || len(got.Materials) != 0 {
		t.Fatalf("Cut = %q, %v, want nothing", names(got), err)
	}
	d.Shares[0].To = "role.voter ||"
	if _, err := sdkmaterials.Cut(s, d, worker, time.Now()); err == nil || !strings.HasPrefix(err.Error(), "shares[0].to: ") {
		t.Fatalf("Cut = %v, want a compile error at shares[0].to", err)
	}
}

func TestCutNeedsTheMaterials(t *testing.T) {
	s := acmedbSecrets(t)
	_, err := sdkmaterials.Cut(s, acmedb(), worker, time.Now())
	want := "cluster db-a: the secrets file lacks declared materials: clusterToken (random), replicationCA (x509-ca). Generate them with chalkctl secrets sync --cluster db-a"
	if err == nil || err.Error() != want {
		t.Fatalf("Cut = %v, want %q", err, want)
	}
}

// TestCutDuringARotation cuts a holder's CA during a rotation of its group: the next certificate
// is accepted in the accept phase, the old one after the switch, none after the finish.
func TestCutDuringARotation(t *testing.T) {
	now := time.Now()
	s := secretstest.Cluster(t, "lab", now)
	d := secretstest.Declarations()
	old := s.Materials["ca"].Current.Certificate
	cut := func() *nodev1.Material {
		t.Helper()
		got, err := sdkmaterials.Cut(s, d, controlPlane, now)
		if err != nil {
			t.Fatal(err)
		}
		return find(t, got, "ca")
	}
	accepted := func(m *nodev1.Material) []string {
		var out []string
		for _, a := range m.Accepted {
			out = append(out, string(a))
		}
		return out
	}
	if err := s.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: "cas"}, d, now); err != nil {
		t.Fatal(err)
	}
	next := s.Materials["ca"].Next.Certificate
	ca := cut()
	if !strings.HasPrefix(string(ca.Current), old) || !strings.Contains(string(ca.Current), "PRIVATE KEY") || !slices.Equal(accepted(ca), []string{next}) {
		t.Errorf("during accept: current %.40q, accepted %d", ca.Current, len(ca.Accepted))
	}
	for _, step := range []func() error{
		func() error { return s.RecordApplied(now) }, func() error { return s.SwitchRotation() },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if ca := cut(); !strings.HasPrefix(string(ca.Current), next) || !slices.Equal(accepted(ca), []string{old}) {
		t.Errorf("after the switch: current %.40q, accepted %d", ca.Current, len(ca.Accepted))
	}
	for _, step := range []func() error{
		func() error { return s.RecordApplied(now) }, func() error { return s.RefreshRotation() },
		func() error { return s.RecordApplied(now) }, func() error { return s.FinishRotation() },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if ca := cut(); len(ca.Accepted) != 0 {
		t.Errorf("after the finish %d accepted", len(ca.Accepted))
	}
}

// A holder of a CA that asks to be cross-signed, with its key or as trust, gets its cross
// certificate from the begin of a rotation to its finish; another CA has none, and none has one
// after the finish.
func TestCutGivesTheCrossCertificate(t *testing.T) {
	now := time.Now()
	d := secretstest.Declarations()
	declared := d.Materials["ca"]
	declared.CrossSign = true
	d.Materials["ca"] = declared
	s := secretstest.Cluster(t, "lab", now)
	// The current CA was made with crossSign set, so it can sign a cross certificate.
	current, err := clustersecrets.GenerateValue(declared, now)
	if err != nil {
		t.Fatal(err)
	}
	s.Materials["ca"].Current = current
	crosses := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		for _, n := range []sdkmaterials.Node{controlPlane, worker} {
			got, err := sdkmaterials.Cut(s, d, n, now)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range got.Materials {
				if len(m.CrossSigned) > 0 {
					out[n.Name+"/"+m.Name] = string(m.CrossSigned)
				}
			}
		}
		return out
	}
	if got := crosses(); len(got) != 0 {
		t.Fatalf("before the rotation: %v", slices.Sorted(maps.Keys(got)))
	}
	if err := s.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: "cas"}, d, now); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"cp1/ca": s.CrossSignedOf("ca"), "w1/ca": s.CrossSignedOf("ca")}
	for _, step := range []func() error{
		func() error { return nil },
		func() error { return s.RecordApplied(now) }, s.SwitchRotation,
		func() error { return s.RecordApplied(now) }, s.RefreshRotation,
		func() error { return s.RecordApplied(now) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
		if got := crosses(); !maps.Equal(got, want) || want["cp1/ca"] == "" {
			t.Errorf("%s phase: cross certificates %v", s.Rotation.Phase, slices.Sorted(maps.Keys(got)))
		}
	}
	if err := s.FinishRotation(); err != nil {
		t.Fatal(err)
	}
	if got := crosses(); len(got) != 0 {
		t.Errorf("after the finish: %v", slices.Sorted(maps.Keys(got)))
	}
}
