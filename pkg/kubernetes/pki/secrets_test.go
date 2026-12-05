package pki

import (
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/pki/pkitest"
)

var now = time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)

func secrets(t *testing.T) *clustersecrets.KubernetesSecrets {
	t.Helper()
	k := secretstest.KubernetesSecrets(t, now)
	return k
}

func roots(t *testing.T, ca pki.CertKey) *x509.CertPool {
	t.Helper()
	cert, err := pki.ParseCertificate([]byte(ca.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	p := x509.NewCertPool()
	p.AddCert(cert)
	return p
}

func TestShareByKind(t *testing.T) {
	k := secrets(t)
	secrets := withNodeCA(t, k)
	cp, err := secretsFor(t, secrets, kubernetes.KindControlPlane, "cp1", now)
	if err != nil {
		t.Fatal(err)
	}
	if cp.NodeCA == nil || *cp.NodeCA != secretstest.NodeCA(t, *secrets) {
		t.Error("the control-plane share lacks the node CA")
	}
	if cp.CA != k.CA || *cp.EtcdCA != k.EtcdCA || *cp.FrontProxyCA != k.FrontProxyCA || *cp.KubeletServingCA != k.KubeletServingCA || cp.ServiceAccountKey != k.ServiceAccountKey ||
		string(cp.EncryptionKey) != string(k.EncryptionKey) || cp.Kubelet != nil {
		t.Error("the control-plane share lacks a secret of the control plane")
	}

	w, err := secretsFor(t, withNodeCA(t, k), kubernetes.KindWorker, "w1", now)
	if err != nil {
		t.Fatal(err)
	}
	if w.CA.Key != "" || w.FrontProxyCA != nil || w.EtcdCA != nil || w.NodeCA != nil || w.ServiceAccountKey != "" || w.EncryptionKey != nil {
		t.Errorf("the worker's materials hold a control-plane secret: %+v", w.Kind())
	}
	if w.KubeletServingCA == nil || *w.KubeletServingCA != (pki.CertKey{Certificate: k.KubeletServingCA.Certificate}) {
		t.Error("the worker share does not hold the kubelet serving CA's certificate alone")
	}
	cert, _, err := w.Kubelet.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if cert.Subject.CommonName != "system:node:w1" || strings.Join(cert.Subject.Organization, ",") != "system:nodes" {
		t.Errorf("kubelet certificate subject %v", cert.Subject)
	}
	if cert.NotAfter.Sub(now) != pki.LeafValidity {
		t.Errorf("kubelet certificate valid until %v", cert.NotAfter)
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots(t, k.CA), CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Errorf("kubelet certificate: %v", err)
	}
	if w.Node() != "w1" {
		t.Errorf("Node() = %q", w.Node())
	}
}

// TestReadSecretsFromTheNode writes the materials of a control plane and a worker as chalkd keeps
// them and reads them back.
func TestReadSecretsFromTheNode(t *testing.T) {
	k := secrets(t)
	for kind, node := range map[string]string{kubernetes.KindControlPlane: "cp1", kubernetes.KindWorker: "w1"} {
		dir := filepath.Join(t.TempDir(), "materials")
		if err := materials.Write(dir, secretstest.KubernetesMaterials(t, *k, pkitest.NodeCA(t, now), kind, node, now)); err != nil {
			t.Fatal(err)
		}
		s, err := ReadSecrets(func(name string) (materials.Files, error) { return materials.Read(dir, name) })
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if s.Kind() != kind || s.CA.Certificate != k.CA.Certificate {
			t.Errorf("%s: read the materials of a %s", kind, s.Kind())
		}
		if err := s.Validate(kind, node); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
	if _, err := ReadSecrets(func(name string) (materials.Files, error) { return materials.Read(t.TempDir(), name) }); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadSecrets without materials = %v, want ErrNotExist", err)
	}
}

func TestValidateRefusesAWorkerHoldingAKey(t *testing.T) {
	k := secrets(t)
	w, _ := workerSecrets(t, k, "w1", now)
	w.EncryptionKey = k.EncryptionKey
	if err := w.Validate(kubernetes.KindWorker, "w1"); err == nil || err.Error() != "a worker holds no CA key, node CA, service account key or encryption key" {
		t.Errorf("Validate = %v", err)
	}
	w, _ = workerSecrets(t, k, "w1", now)
	w.Kubelet = nil
	if err := w.Validate(kubernetes.KindWorker, "w1"); err == nil || err.Error() != "a worker holds a kubelet client certificate" {
		t.Errorf("Validate without the kubelet leaf = %v", err)
	}
	if err := w.Validate("etcd", ""); err == nil {
		t.Error("Validate accepted an unknown kind")
	}
}

func TestShareValidateRefuses(t *testing.T) {
	k := secrets(t)
	other := secrets(t)
	cp := controlPlaneSecrets(t, k, pkitest.NodeCA(t, now))
	w, err := workerSecrets(t, k, "w1", now)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := workerSecrets(t, other, "w1", now)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := IssueAdmin(k.CA, "admin", time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func() Secrets{
		"control plane, no etcd":                             func() Secrets { s := cp; s.EtcdCA = nil; return s },
		"control plane, short key":                           func() Secrets { s := cp; s.EncryptionKey = []byte("short"); return s },
		"worker with the CA key":                             func() Secrets { s := w; s.CA = k.CA; return s },
		"worker, no kubelet":                                 func() Secrets { s := w; s.Kubelet = nil; return s },
		"worker, foreign kubelet":                            func() Secrets { s := w; s.Kubelet = foreign.Kubelet; return s },
		"worker, admin as kubelet":                           func() Secrets { s := w; s.Kubelet = &admin; return s },
		"worker with an SA key":                              func() Secrets { s := w; s.ServiceAccountKey = k.ServiceAccountKey; return s },
		"control plane, no kubelet serving CA":               func() Secrets { s := cp; s.KubeletServingCA = nil; return s },
		"worker, no kubelet serving CA":                      func() Secrets { s := w; s.KubeletServingCA = nil; return s },
		"worker with the kubelet serving CA's key":           func() Secrets { s := w; ca := k.KubeletServingCA; s.KubeletServingCA = &ca; return s },
		"worker, a leaf as kubelet serving CA":               func() Secrets { s := w; s.KubeletServingCA = &pki.CertKey{Certificate: admin.Certificate}; return s },
		"worker, text before the CA":                         func() Secrets { s := w; s.CA.Certificate = "note\n" + s.CA.Certificate; return s },
		"worker, text after the CA":                          func() Secrets { s := w; s.CA.Certificate += "note\n"; return s },
		"worker, two CAs":                                    func() Secrets { s := w; s.CA.Certificate += other.CA.Certificate; return s },
		"control plane, text before the CA":                  func() Secrets { s := cp; s.CA.Certificate = "note\n" + s.CA.Certificate; return s },
		"control plane, text after the CA":                   func() Secrets { s := cp; s.CA.Certificate += "note\n"; return s },
		"control plane, two CAs":                             func() Secrets { s := cp; s.CA.Certificate += other.CA.Certificate; return s },
		"control plane, a key name with a colon":             func() Secrets { s := cp; s.EncryptionKeyName = "a:b"; return s },
		"control plane, a key name with a control character": func() Secrets { s := cp; s.EncryptionKeyName = "a\x1bb"; return s },
		"worker accepting a service-account key": func() Secrets {
			s := w
			pub, _ := pki.ServiceAccountPublicKey(other.ServiceAccountKey)
			s.Accepted = &clustersecrets.KubernetesAccepted{ServiceAccountKeys: []string{pub}}
			return s
		},
		"worker accepting an encryption key": func() Secrets {
			s := w
			s.Accepted = &clustersecrets.KubernetesAccepted{EncryptionKeys: []clustersecrets.EncryptionKey{{Name: "old", Key: other.EncryptionKey}}}
			return s
		},
	} {
		if s := edit(); s.Validate(s.Kind(), "") == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestShareStringRedacted(t *testing.T) {
	s := controlPlaneSecrets(t, secrets(t), pkitest.NodeCA(t, now))
	out := fmt.Sprintf("%v %+v %#v", s, s, s)
	if strings.Contains(out, "PRIVATE KEY") {
		t.Errorf("formatted share leaks a key: %s", out)
	}
}

func TestKubeconfig(t *testing.T) {
	k := secrets(t)
	admin, err := IssueAdmin(k.CA, "admin", 8760*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, err := admin.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cert.Subject.Organization, ",") != "chalkos:cluster-admins" || cert.NotAfter.Sub(now) != 8760*time.Hour {
		t.Errorf("admin certificate: %v until %v", cert.Subject, cert.NotAfter)
	}
	data, err := Kubeconfig{Name: "lab", Server: "https://127.0.0.1:16443", ServerName: "10.0.0.10", CA: []byte(k.CA.Certificate), Client: admin}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var kc kubeconfigFile
	if err := json.Unmarshal(data, &kc); err != nil {
		t.Fatal(err)
	}
	c := kc.Clusters[0].Cluster
	if c.Server != "https://127.0.0.1:16443" || c.TLSServerName != "10.0.0.10" || string(c.CertificateAuthorityData) != k.CA.Certificate ||
		string(kc.Users[0].User.ClientCertificateData) != admin.Certificate || string(kc.Users[0].User.ClientKeyData) != admin.Key || kc.CurrentContext != "lab" {
		// The kubeconfig embeds the client key, so describe it rather than print it.
		t.Errorf("kubeconfig: server %q, tls-server-name %q, context %q, or its CA, certificate or key differ",
			c.Server, c.TLSServerName, kc.CurrentContext)
	}

	files, err := Kubeconfig{Name: "lab", Server: "https://10.0.0.10:6443", CAFile: "/ca.crt", ClientFile: "/client.pem"}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "apiVersion": "v1",
  "clusters": [
    {
      "cluster": {
        "certificate-authority": "/ca.crt",
        "server": "https://10.0.0.10:6443"
      },
      "name": "lab"
    }
  ],
  "contexts": [
    {
      "context": {
        "cluster": "lab",
        "user": "lab"
      },
      "name": "lab"
    }
  ],
  "current-context": "lab",
  "kind": "Config",
  "users": [
    {
      "name": "lab",
      "user": {
        "client-certificate": "/client.pem",
        "client-key": "/client.pem"
      }
    }
  ]
}
`
	if string(files) != want {
		t.Errorf("kubeconfig with files =\n%s\nwant\n%s", files, want)
	}
	if _, err := (Kubeconfig{Name: "lab", Server: "https://x"}).Encode(); err == nil {
		t.Error("encoded a kubeconfig without credentials")
	}
	for name, kc := range map[string]Kubeconfig{
		"client file": {Name: "lab", Server: "https://x", CAFile: "/ca.crt", ClientFile: "/client.pem", TokenFile: "/token"},
		"client":      {Name: "lab", Server: "https://x", CAFile: "/ca.crt", Client: admin, TokenFile: "/token"},
	} {
		if _, err := kc.Encode(); err == nil {
			t.Errorf("encoded a kubeconfig with a token file and a %s", name)
		}
	}
	if _, err := IssueAdmin(k.CA, "admin", 0, now); err == nil {
		t.Error("issued an admin certificate without validity")
	}
}

func TestControlPlaneShareRejectsSharedCAs(t *testing.T) {
	k := secrets(t)
	for _, tc := range []struct {
		name, a, b string
		edit       func(s *Secrets)
	}{
		{"etcd CA is the Kubernetes CA", "kubernetes.ca", "kubernetes.etcdCA", func(s *Secrets) { ca := s.CA; s.EtcdCA = &ca }},
		{"front-proxy CA is the Kubernetes CA", "kubernetes.ca", "kubernetes.frontProxyCA", func(s *Secrets) { ca := s.CA; s.FrontProxyCA = &ca }},
		{"etcd CA is the front-proxy CA", "kubernetes.frontProxyCA", "kubernetes.etcdCA", func(s *Secrets) { ca := *s.FrontProxyCA; s.EtcdCA = &ca }},
		{"kubelet serving CA is the Kubernetes CA", "kubernetes.ca", "kubernetes.kubeletServingCA", func(s *Secrets) { ca := s.CA; s.KubeletServingCA = &ca }},
	} {
		s := controlPlaneSecrets(t, k, pkitest.NodeCA(t, now))
		tc.edit(&s)
		err := s.Validate(s.Kind(), "")
		if err == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		msg := err.Error()
		if !strings.Contains(msg, tc.a+" and "+tc.b) {
			t.Errorf("%s: error %q does not name %s and %s", tc.name, msg, tc.a, tc.b)
		}
		if strings.Contains(msg, "PRIVATE KEY") || strings.Contains(msg, "CERTIFICATE") {
			t.Errorf("%s: error contains key material: %q", tc.name, msg)
		}
	}
}

func TestShareValidateKubeletSubject(t *testing.T) {
	k := secrets(t)
	w, err := workerSecrets(t, k, "w1", now)
	if err != nil {
		t.Fatal(err)
	}
	for name, leaf := range map[string]pki.Leaf{
		"in system:masters":           {CommonName: NodeUserPrefix + "w1", Organization: []string{MastersGroup}, Client: true},
		"in system:nodes and masters": {CommonName: NodeUserPrefix + "w1", Organization: []string{NodesGroup, MastersGroup}, Client: true},
		"without a name":              {CommonName: NodeUserPrefix, Organization: []string{NodesGroup}, Client: true},
		"with an invalid name":        {CommonName: NodeUserPrefix + "W_1", Organization: []string{NodesGroup}, Client: true},
	} {
		ck, err := pki.IssueLeaf(k.CA, leaf, now)
		if err != nil {
			t.Fatal(err)
		}
		s := w
		s.Kubelet = &ck
		if err := s.Validate(s.Kind(), ""); err == nil {
			t.Errorf("accepted a kubelet certificate %s", name)
		}
	}
	if err := w.Validate(w.Kind(), ""); err != nil {
		t.Errorf("rejected a valid worker share: %v", err)
	}
}

func TestShareValidateFor(t *testing.T) {
	k := secrets(t)
	w2, err := workerSecrets(t, k, "w2", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := w2.Validate(w2.Kind(), "w1"); err == nil {
		t.Error("w1 accepted a share for w2")
	}
	if err := w2.Validate(w2.Kind(), "w2"); err != nil {
		t.Errorf("w2 rejected its share: %v", err)
	}
	if cp := controlPlaneSecrets(t, k, pkitest.NodeCA(t, now)); cp.Validate(cp.Kind(), "cp1") != nil {
		t.Error("cp1 rejected its materials")
	}
	bad := w2
	bad.ServiceAccountKey = k.ServiceAccountKey
	if err := bad.Validate(bad.Kind(), "w2"); err == nil {
		t.Error("ValidateFor accepted a share Validate rejects")
	}
}

// withNodeCA returns secrets with the Kubernetes secrets and a node CA.
func withNodeCA(t *testing.T, k *clustersecrets.KubernetesSecrets) *clustersecrets.Secrets {
	t.Helper()
	s := secretstest.Kubernetes(t, "lab", now)
	if err := s.SetKubernetes("lab", *k); err != nil {
		t.Fatal(err)
	}
	return &s
}

// kubeOf is the Kubernetes view of the cluster lab of s.
func kubeOf(t *testing.T, s *clustersecrets.Secrets) clustersecrets.KubernetesSecrets {
	t.Helper()
	k, err := s.KubernetesOf("lab")
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// clusterOf is the cluster a rotation of kind names: lab for all but the OS CA's.
func clusterOf(kind clustersecrets.RotationKind) string {
	if kind == clustersecrets.RotateOSCA {
		return ""
	}
	return "lab"
}

func TestShareNodeCA(t *testing.T) {
	k := secrets(t)
	nodeCA := pkitest.NodeCA(t, now)
	w, err := workerSecrets(t, k, "w1", now)
	if err != nil {
		t.Fatal(err)
	}
	w.NodeCA = &nodeCA
	without := controlPlaneSecrets(t, k, nodeCA)
	without.NodeCA = nil
	osCA, err := pki.NewOSCA(now)
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]Secrets{
		"a worker share with the node CA":          w,
		"a control-plane share without it":         without,
		"a control-plane share with the OS CA":     controlPlaneSecrets(t, k, osCA),
		"a control-plane share with a leaf CA":     controlPlaneSecrets(t, k, k.FrontProxyCA),
		"a control-plane share with a key-less CA": controlPlaneSecrets(t, k, pki.CertKey{Certificate: nodeCA.Certificate}),
	} {
		if err := s.Validate(s.Kind(), ""); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestControlPlaneShareAcceptsNoCAOfTheNodeCAsKey checks that a CA a control plane accepts never
// shares the node CA's key: certificates the node CA issued would verify as that CA's.
func TestControlPlaneShareAcceptsNoCAOfTheNodeCAsKey(t *testing.T) {
	k := secrets(t)
	nodeCA := pkitest.NodeCA(t, now)
	_, key, err := nodeCA.Parse()
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "copy"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	next, err := pki.NewCA("next front-proxy CA", now)
	if err != nil {
		t.Fatal(err)
	}
	etcd, err := pki.NewCA("next etcd CA", now)
	if err != nil {
		t.Fatal(err)
	}
	s := controlPlaneSecrets(t, k, nodeCA)
	s.Accepted = &clustersecrets.KubernetesAccepted{CA: []string{string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}, FrontProxyCA: []string{next.Certificate}, EtcdCA: []string{etcd.Certificate}}
	if err := s.Validate(s.Kind(), ""); err == nil || !strings.Contains(err.Error(), "nodeCA") {
		t.Errorf("err = %v, want a refusal naming the node CA", err)
	}
}
