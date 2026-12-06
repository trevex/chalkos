package chalkd

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

func certificateNamed(list []*nodev1.CertificateStatus, name string) *nodev1.CertificateStatus {
	i := slices.IndexFunc(list, func(c *nodev1.CertificateStatus) bool { return c.Name == name })
	if i < 0 {
		return nil
	}
	return list[i]
}

// TestStatusReportsMaterials reports the x509-ca materials and the leaves the node holds.
func TestStatusReportsMaterials(t *testing.T) {
	c := newCreds(t)
	s, _ := newTestServer(t, normal, vda)
	s.Certificate = loadedCertificate(t, c, c.node)
	ms := labMaterials(t, true, "n1")
	// A leaf issued from the first CA, as a declared leaf is.
	i := slices.IndexFunc(ms.Materials, func(m *nodev1.Material) bool { return materials.Type(m.Type) == materials.X509CA })
	f, err := materials.FilesOf(ms.Materials[i])
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := pki.IssueLeaf(pki.CertKey{Certificate: string(f.Cert), Key: string(f.Key)}, pki.Leaf{CommonName: "n1", Client: true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ms.Materials = append(ms.Materials, &nodev1.Material{Name: "client", Type: string(materials.Leaf), Leaf: []byte(leaf.Certificate + leaf.Key)})
	if err := materials.Write(materialsDir(s.Paths.StateDir), ms); err != nil {
		t.Fatal(err)
	}
	got := status(t, s).Certificates
	var cas, leaves int
	for _, m := range ms.Materials {
		switch materials.Type(m.Type) {
		case materials.X509CA:
			cas++
			if certificateNamed(got, "material "+m.Name) == nil {
				t.Errorf("Status lacks the material %s: %v", m.Name, got)
			}
		case materials.Leaf:
			leaves++
			if st := certificateNamed(got, "leaf "+m.Name); st == nil || st.Issuer == "" {
				t.Errorf("Status lacks the leaf %s, or its issuer: %v", m.Name, st)
			}
		}
	}
	if cas == 0 || leaves == 0 {
		t.Fatalf("the lab's materials hold %d CAs and %d leaves", cas, leaves)
	}
}

// TestStatusReportsDeclaredFiles reports the certificates and trusted keys of the files the image
// declares, a missing file as its certificate's problem unless it is optional.
func TestStatusReportsDeclaredFiles(t *testing.T) {
	c := newCreds(t)
	s, _ := newTestServer(t, normal, vda)
	s.Certificate = loadedCertificate(t, c, c.node)
	dir := t.TempDir()
	ca, err := pki.NewCA("acme CA", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	server, err := pki.IssueLeaf(ca, pki.Leaf{CommonName: "apiserver", Server: true, Validity: time.Hour}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "ca.crt"), ca.Certificate)
	write(t, filepath.Join(dir, "apiserver.crt"), server.Certificate+server.Key)
	write(t, filepath.Join(dir, "sa.pub"), string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})))
	writeContract(t, s, contract.StatusFilesFile, `{
		"certificates": {
			"apiserver": {"file": "`+filepath.Join(dir, "apiserver.crt")+`"},
			"kubelet": {"file": "`+filepath.Join(dir, "missing.crt")+`", "optional": true},
			"scheduler": {"file": "`+filepath.Join(dir, "scheduler.crt")+`"}},
		"trusts": {
			"acme-ca": {"files": ["`+filepath.Join(dir, "ca.crt")+`"], "issuingLeaf": "`+filepath.Join(dir, "apiserver.crt")+`"},
			"service-account": {"files": ["`+filepath.Join(dir, "sa.pub")+`"]}}}`)
	st := status(t, s)
	caCert, _ := pki.ParseCertificate([]byte(ca.Certificate))
	if a := certificateNamed(st.Certificates, "apiserver"); a == nil || a.NotAfter == nil || a.Problem != "" {
		t.Errorf("apiserver: %v", a)
	}
	if certificateNamed(st.Certificates, "kubelet") != nil {
		t.Error("an optional missing file is reported")
	}
	if sch := certificateNamed(st.Certificates, "scheduler"); sch == nil || !strings.Contains(sch.Problem, "cannot read") {
		t.Errorf("scheduler: %v", sch)
	}
	trust := map[string]*nodev1.TrustStatus{}
	for _, tr := range st.Trust {
		trust[tr.Name] = tr
	}
	if tr := trust["acme-ca"]; tr == nil || tr.Issuing != pki.Fingerprint(caCert.Raw) || !slices.Equal(tr.Fingerprints, []string{pki.Fingerprint(caCert.Raw)}) {
		t.Errorf("acme-ca: %v", tr)
	}
	if tr := trust["service-account"]; tr == nil || !slices.Equal(tr.Fingerprints, []string{pki.Fingerprint(der)}) {
		t.Errorf("service-account: %v", tr)
	}
}
