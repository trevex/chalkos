package pki

import (
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/kubernetes"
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
	cp, err := ShareFor(secrets, "lab", kubernetes.KindControlPlane, "cp1", now)
	if err != nil {
		t.Fatal(err)
	}
	if cp.NodeCA == nil || *cp.NodeCA != secrets.NodeCA() {
		t.Error("the control-plane share lacks the node CA")
	}
	if cp.CA != k.CA || *cp.EtcdCA != k.EtcdCA || *cp.FrontProxyCA != k.FrontProxyCA || *cp.KubeletServingCA != k.KubeletServingCA || cp.ServiceAccountKey != k.ServiceAccountKey ||
		string(cp.EncryptionKey) != string(k.EncryptionKey) || cp.Kubelet != nil {
		t.Error("the control-plane share lacks a secret of the control plane")
	}

	w, err := ShareFor(withNodeCA(t, k), "lab", kubernetes.KindWorker, "w1", now)
	if err != nil {
		t.Fatal(err)
	}
	if w.CA.Key != "" || w.FrontProxyCA != nil || w.EtcdCA != nil || w.NodeCA != nil || w.ServiceAccountKey != "" || w.EncryptionKey != nil {
		t.Errorf("the worker share holds a control-plane secret: %+v", w.Kind)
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
	if _, err := ShareFor(withNodeCA(t, k), "lab", "etcd", "e1", now); err == nil {
		t.Error("issued a share of an unknown kind")
	}
}

func TestParseShare(t *testing.T) {
	k := secrets(t)
	for _, kind := range []string{kubernetes.KindControlPlane, kubernetes.KindWorker} {
		s, err := ShareFor(withNodeCA(t, k), "lab", kind, "n1", now)
		if err != nil {
			t.Fatal(err)
		}
		data, err := s.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseShare(data); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
}

func TestShareValidateRefuses(t *testing.T) {
	k := secrets(t)
	other := secrets(t)
	cp := ControlPlaneShare(k, pkitest.NodeCA(t, now))
	w, err := WorkerShare(k, "w1", now)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := WorkerShare(other, "w1", now)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := IssueAdmin(k.CA, "admin", time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func() Share{
		"unknown kind":                                       func() Share { s := cp; s.Kind = "etcd"; return s },
		"control plane, no etcd":                             func() Share { s := cp; s.EtcdCA = nil; return s },
		"control plane, short key":                           func() Share { s := cp; s.EncryptionKey = []byte("short"); return s },
		"worker with the CA key":                             func() Share { s := w; s.CA = k.CA; return s },
		"worker, no kubelet":                                 func() Share { s := w; s.Kubelet = nil; return s },
		"worker, foreign kubelet":                            func() Share { s := w; s.Kubelet = foreign.Kubelet; return s },
		"worker, admin as kubelet":                           func() Share { s := w; s.Kubelet = &admin; return s },
		"worker with an SA key":                              func() Share { s := w; s.ServiceAccountKey = k.ServiceAccountKey; return s },
		"control plane, no kubelet serving CA":               func() Share { s := cp; s.KubeletServingCA = nil; return s },
		"worker, no kubelet serving CA":                      func() Share { s := w; s.KubeletServingCA = nil; return s },
		"worker with the kubelet serving CA's key":           func() Share { s := w; ca := k.KubeletServingCA; s.KubeletServingCA = &ca; return s },
		"worker, a leaf as kubelet serving CA":               func() Share { s := w; s.KubeletServingCA = &pki.CertKey{Certificate: admin.Certificate}; return s },
		"worker, text before the CA":                         func() Share { s := w; s.CA.Certificate = "note\n" + s.CA.Certificate; return s },
		"worker, text after the CA":                          func() Share { s := w; s.CA.Certificate += "note\n"; return s },
		"worker, two CAs":                                    func() Share { s := w; s.CA.Certificate += other.CA.Certificate; return s },
		"control plane, text before the CA":                  func() Share { s := cp; s.CA.Certificate = "note\n" + s.CA.Certificate; return s },
		"control plane, text after the CA":                   func() Share { s := cp; s.CA.Certificate += "note\n"; return s },
		"control plane, two CAs":                             func() Share { s := cp; s.CA.Certificate += other.CA.Certificate; return s },
		"control plane, a key name with a colon":             func() Share { s := cp; s.EncryptionKeyName = "a:b"; return s },
		"control plane, a key name with a control character": func() Share { s := cp; s.EncryptionKeyName = "a\x1bb"; return s },
		"worker accepting a service-account key": func() Share {
			s := w
			pub, _ := pki.ServiceAccountPublicKey(other.ServiceAccountKey)
			s.Accepted = &clustersecrets.KubernetesAccepted{ServiceAccountKeys: []string{pub}}
			return s
		},
		"worker accepting an encryption key": func() Share {
			s := w
			s.Accepted = &clustersecrets.KubernetesAccepted{EncryptionKeys: []clustersecrets.EncryptionKey{{Name: "old", Key: other.EncryptionKey}}}
			return s
		},
	} {
		if err := edit().Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestShareStringRedacted(t *testing.T) {
	s := ControlPlaneShare(secrets(t), pkitest.NodeCA(t, now))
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
		edit       func(s *Share)
	}{
		{"etcd CA is the Kubernetes CA", "kubernetes.ca", "kubernetes.etcdCA", func(s *Share) { ca := s.CA; s.EtcdCA = &ca }},
		{"front-proxy CA is the Kubernetes CA", "kubernetes.ca", "kubernetes.frontProxyCA", func(s *Share) { ca := s.CA; s.FrontProxyCA = &ca }},
		{"etcd CA is the front-proxy CA", "kubernetes.frontProxyCA", "kubernetes.etcdCA", func(s *Share) { ca := *s.FrontProxyCA; s.EtcdCA = &ca }},
		{"kubelet serving CA is the Kubernetes CA", "kubernetes.ca", "kubernetes.kubeletServingCA", func(s *Share) { ca := s.CA; s.KubeletServingCA = &ca }},
	} {
		s := ControlPlaneShare(k, pkitest.NodeCA(t, now))
		tc.edit(&s)
		err := s.Validate()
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

func TestParseShareStrict(t *testing.T) {
	k := secrets(t)
	w, err := WorkerShare(k, "w1", now)
	if err != nil {
		t.Fatal(err)
	}
	data, err := w.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	fields["caKey"] = k.CA.Key
	extra, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseShare(extra); err == nil {
		t.Error("accepted a worker share with an unknown caKey field")
	} else if strings.Contains(err.Error(), "PRIVATE KEY") {
		t.Errorf("error contains a key: %v", err)
	}
	for name, trailing := range map[string][]byte{
		"garbage":       append(append([]byte{}, data...), []byte("garbage")...),
		"second object": append(append([]byte{}, data...), data...),
	} {
		if _, err := ParseShare(trailing); err == nil {
			t.Errorf("accepted a share followed by %s", name)
		}
	}
	if _, err := ParseShare(append(append([]byte{}, data...), '\n')); err != nil {
		t.Errorf("rejected a share with a trailing newline: %v", err)
	}
}

func TestShareValidateKubeletSubject(t *testing.T) {
	k := secrets(t)
	w, err := WorkerShare(k, "w1", now)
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
		if err := s.Validate(); err == nil {
			t.Errorf("accepted a kubelet certificate %s", name)
		}
	}
	if err := w.Validate(); err != nil {
		t.Errorf("rejected a valid worker share: %v", err)
	}
}

func TestShareValidateFor(t *testing.T) {
	k := secrets(t)
	w2, err := WorkerShare(k, "w2", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := w2.ValidateFor("w1"); err == nil {
		t.Error("w1 accepted a share for w2")
	}
	if err := w2.ValidateFor("w2"); err != nil {
		t.Errorf("w2 rejected its share: %v", err)
	}
	if err := ControlPlaneShare(k, pkitest.NodeCA(t, now)).ValidateFor("cp1"); err != nil {
		t.Errorf("cp1 rejected its share: %v", err)
	}
	bad := w2
	bad.ServiceAccountKey = k.ServiceAccountKey
	if err := bad.ValidateFor("w2"); err == nil {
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

// clusterOf is the cluster a rotation of kind names: lab for the Kubernetes kinds.
func clusterOf(kind clustersecrets.RotationKind) string {
	if kind.Core() {
		return ""
	}
	return "lab"
}

func TestShareNodeCA(t *testing.T) {
	k := secrets(t)
	nodeCA := pkitest.NodeCA(t, now)
	w, err := WorkerShare(k, "w1", now)
	if err != nil {
		t.Fatal(err)
	}
	w.NodeCA = &nodeCA
	without := ControlPlaneShare(k, nodeCA)
	without.NodeCA = nil
	osCA, err := pki.NewOSCA(now)
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]Share{
		"a worker share with the node CA":          w,
		"a control-plane share without it":         without,
		"a control-plane share with the OS CA":     ControlPlaneShare(k, osCA),
		"a control-plane share with a leaf CA":     ControlPlaneShare(k, k.FrontProxyCA),
		"a control-plane share with a key-less CA": ControlPlaneShare(k, pki.CertKey{Certificate: nodeCA.Certificate}),
	} {
		if err := s.Validate(); err == nil {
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
	s := ControlPlaneShare(k, nodeCA)
	s.Accepted = &clustersecrets.KubernetesAccepted{CA: []string{string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}, FrontProxyCA: []string{next.Certificate}, EtcdCA: []string{etcd.Certificate}}
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "nodeCA") {
		t.Errorf("err = %v, want a refusal naming the node CA", err)
	}
}
