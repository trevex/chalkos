package nodetrust_test

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/nodetrust"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/trustlists"
)

// cluster is a cluster CA, the node issuer of cluster lab and one of cluster other.
type cluster struct {
	clusterCA, lab, other pki.CertKey
}

func newCluster(t *testing.T) cluster {
	t.Helper()
	now := time.Now()
	clusterCA, err := pki.NewClusterCA("lab", now)
	if err != nil {
		t.Fatal(err)
	}
	lab, err := pki.NewNodeIssuer(clusterCA, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	other, err := pki.NewNodeIssuer(clusterCA, "other", now)
	if err != nil {
		t.Fatal(err)
	}
	return cluster{clusterCA, lab, other}
}

func (c cluster) node(t *testing.T, ca pki.CertKey, name string) pki.CertKey {
	t.Helper()
	ck, err := pki.IssueNode(ca, pki.NodeNames{CommonName: name, DNSNames: []string{name}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return ck
}

// revocations is the revocation list of version 1 that refuses name's certificates issued before
// now, signed by the cluster CA.
func (c cluster) revocations(t *testing.T, name string) *trustlists.SignedList {
	t.Helper()
	data, err := json.Marshal(trustlists.Revocations{Version: 1, Entries: []trustlists.Revocation{{Name: name, IssuedBefore: time.Now().Add(2 * time.Hour)}}})
	if err != nil {
		t.Fatal(err)
	}
	sig, err := pki.SignList(c.clusterCA, data)
	if err != nil {
		t.Fatal(err)
	}
	return &trustlists.SignedList{Version: 1, List: data, Signature: sig}
}

// publish writes the public trust of a node of lab, which holds the certificate given, to a new
// directory, and the node's credentials to another.
func (c cluster) publish(t *testing.T, cert pki.CertKey, revocations *trustlists.SignedList) (dir, creds string) {
	t.Helper()
	dir, creds = t.TempDir(), t.TempDir()
	trust := trustlists.File{Cluster: "lab", NodeIssuer: c.lab.Certificate, Revocations: revocations}
	if err := nodetrust.Write(dir, c.clusterCA.Certificate, trust, cert.Certificate); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{nodetrust.CertificateCredential: cert.Certificate, nodetrust.KeyCredential: cert.Key} {
		if err := os.WriteFile(filepath.Join(creds, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, creds
}

func chainOf(t *testing.T, ck pki.CertKey) []*x509.Certificate {
	t.Helper()
	certs, err := pki.ParseBundle(ck.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	return certs
}

func TestVerifyNode(t *testing.T) {
	c := newCluster(t)
	n1 := c.node(t, c.lab, "n1")
	dir, _ := c.publish(t, n1, c.revocations(t, "n3"))
	trust, err := nodetrust.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if trust.Cluster != "lab" || len(trust.NodeIssuers) != 1 || len(trust.ClusterCAs) != 1 {
		t.Fatalf("trust %+v", trust)
	}
	if err := trust.VerifyNode(chainOf(t, c.node(t, c.lab, "n2"))); err != nil {
		t.Errorf("a node of lab: %v", err)
	}
	if err := trust.VerifyNode(chainOf(t, c.node(t, c.lab, "n2"))[:1]); err != nil {
		t.Errorf("a node of lab that presents its certificate alone: %v", err)
	}
	for name, tc := range map[string]struct {
		chain []*x509.Certificate
		want  string
	}{
		"another cluster": {chainOf(t, c.node(t, c.other, "x1")), "must present a certificate from one of its node issuers"},
		"revoked":         {chainOf(t, c.node(t, c.lab, "n3")), "before the cutoff"},
		"no certificate":  {nil, "presents no certificate"},
	} {
		if err := trust.VerifyNode(tc.chain); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	foreign, err := pki.NewClusterCA("lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := pki.NewNodeIssuer(foreign, "lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := trust.VerifyNode(chainOf(t, c.node(t, stranger, "n9"))); err == nil || !strings.Contains(err.Error(), "the peer's certificate") {
		t.Errorf("a node of another cluster CA: %v", err)
	}
}

// Two nodes of lab talk through the TLS configurations; a node of another cluster is refused, and
// a revocation written to the public trust takes effect at the next handshake.
func TestTLSConfigs(t *testing.T) {
	c := newCluster(t)
	serverDir, serverCreds := c.publish(t, c.node(t, c.lab, "n1"), nil)
	clientDir, clientCreds := c.publish(t, c.node(t, c.lab, "n2"), nil)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", nodetrust.ServerConfig(serverDir, serverCreds))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				if err := conn.(*tls.Conn).Handshake(); err == nil {
					io.WriteString(conn, "hello")
				}
			}()
		}
	}()
	dial := func(dir, creds string) error {
		conn, err := tls.Dial("tcp", ln.Addr().String(), nodetrust.ClientConfig(dir, creds))
		if err != nil {
			return err
		}
		defer conn.Close()
		got, err := io.ReadAll(conn)
		if err == nil && string(got) != "hello" {
			err = io.ErrUnexpectedEOF
		}
		return err
	}
	if err := dial(clientDir, clientCreds); err != nil {
		t.Fatalf("n2 to n1: %v", err)
	}
	_, strangerCreds := c.publish(t, c.node(t, c.other, "x1"), nil)
	if err := dial(clientDir, strangerCreds); err == nil {
		t.Error("a node of another cluster was accepted")
	}
	// n1 learns that n2 is revoked.
	trust := trustlists.File{Cluster: "lab", NodeIssuer: c.lab.Certificate, Revocations: c.revocations(t, "n2")}
	if err := nodetrust.Write(serverDir, c.clusterCA.Certificate, trust, c.lab.Certificate); err != nil {
		t.Fatal(err)
	}
	if err := dial(clientDir, clientCreds); err == nil {
		t.Error("a revoked node was accepted")
	}
}

// Write keeps the cluster CAs in cluster-ca.pem and the node issuers in trust.json's nodeIssuer,
// the names flavors read.
func TestWriteNamesTheClusterCA(t *testing.T) {
	c := newCluster(t)
	dir, _ := c.publish(t, c.node(t, c.lab, "n1"), nil)
	if data, err := os.ReadFile(filepath.Join(dir, "cluster-ca.pem")); err != nil || string(data) != c.clusterCA.Certificate {
		t.Errorf("cluster-ca.pem: %q, %v", data, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["nodeIssuer"]; !ok {
		t.Errorf("trust.json = %s, want nodeIssuer", data)
	}
	if _, ok := fields["nodeCA"]; ok {
		t.Errorf("trust.json = %s, still names nodeCA", data)
	}
}
