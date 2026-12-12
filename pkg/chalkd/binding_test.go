package chalkd

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/installstate"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// TestNodePeerOfAnotherClusterIsRefused checks the issuer binding: a node of cluster lab refuses a
// node peer whose certificate another cluster's node issuer issued, although the same cluster CA
// signed that node issuer, and accepts its own cluster's nodes and the cluster CA's clients as
// before.
func TestNodePeerOfAnotherClusterIsRefused(t *testing.T) {
	c := newCreds(t)
	s, _ := newTestServer(t, normal, vda)
	writeIdentity(t, s, "{}")
	var err error
	if s.Certificate, err = LoadNodeCertificate(nodeCertificateDir(t, c)); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	dbA, err := pki.NewNodeIssuer(c.ca, "db-a", now)
	if err != nil {
		t.Fatal(err)
	}
	pairOf := func(ca pki.CertKey, name string) *tls.Certificate {
		ck, err := pki.IssueNode(ca, pki.NodeNames{CommonName: name}, now)
		if err != nil {
			t.Fatal(err)
		}
		pair, _ := tls.X509KeyPair([]byte(ck.Certificate), []byte(ck.Key))
		return &pair
	}
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	addr := serveTLS(t, s.Handler(), TLSConfig(s.Certificate.GetCertificate, s.Certificate.ClientCAs))
	for name, tc := range map[string]struct {
		cert *tls.Certificate
		want connect.Code
	}{
		"a node of db-a": {pairOf(dbA, "cp9"), connect.CodeUnauthenticated},
		// A node of lab gets what the node role gets.
		"a node of lab": {pairOf(c.nodeIssuer, "cp2"), connect.CodePermissionDenied},
		"an admin":      {c.clients[pki.RoleAdmin], 0},
	} {
		conn := dial(t, addr, tc.cert)
		if got := call(conn, "Info"); got != tc.want {
			t.Errorf("%s: Info answers %v, want %v", name, got, tc.want)
		}
		conn.Close()
	}
	want := "rejected peer cp9 (issuer chalkos node issuer db-a " + now.UTC().Format("2006-01") + "): a node of cluster lab must present a certificate from node issuer lab"
	if !strings.Contains(logged.String(), want) {
		t.Errorf("the log %q lacks %q", logged.String(), want)
	}
}

// TestTrustBundleIsKeptOnState checks that a trust bundle is written to STATE, ca.crt for the
// cluster CAs and trust.json for the cluster and its node issuers, and that one naming another
// cluster, or none of whose node issuers issued the node's certificate, is refused.
func TestTrustBundleIsKeptOnState(t *testing.T) {
	c := newCreds(t)
	dir := nodeCertificateDir(t, c)
	n, err := LoadNodeCertificate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n.Cluster() != "lab" || len(n.NodeIssuers()) != 1 {
		t.Fatalf("loaded cluster %q with %d node issuers", n.Cluster(), len(n.NodeIssuers()))
	}
	now := time.Now()
	next, _ := pki.NewNodeIssuer(c.ca, "lab", now)
	edge, _ := pki.NewNodeIssuer(c.ca, "edge", now)
	bundle := func(cluster string, nodeIssuers ...pki.CertKey) *nodev1.TrustBundle {
		var certs []string
		for _, ca := range nodeIssuers {
			certs = append(certs, ca.Certificate)
		}
		return &nodev1.TrustBundle{ClusterCa: []byte(c.ca.Certificate), Cluster: cluster, NodeIssuer: []byte(pki.Bundle(certs...))}
	}
	// A bundle of another cluster comes with that cluster's CA.
	edgeCA, _ := pki.NewClusterCA("edge", now)
	edgeIssuer, _ := pki.NewNodeIssuer(edgeCA, "edge", now)
	edgeBundle := &nodev1.TrustBundle{ClusterCa: []byte(edgeCA.Certificate), Cluster: "edge", NodeIssuer: []byte(edgeIssuer.Certificate)}
	for name, tc := range map[string]struct {
		b    *nodev1.TrustBundle
		want string
	}{
		"another cluster":                     {edgeBundle, "the node belongs to cluster lab; a node moves to another cluster by a reinstall"},
		"another cluster under lab's CA":      {bundle("edge", edge), "is not one of cluster edge"},
		"a node issuer naming another":        {bundle("lab", edge), "is not one of cluster lab"},
		"a node issuer that did not issue it": {bundle("lab", next), "the node issuer of the trust bundle does not issue this node's certificate"},
		"no cluster":                          {bundle("", c.nodeIssuer), "names no cluster"},
	} {
		if err := n.ReplaceTrust(tc.b); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	// The new node issuer of a rotation is trusted besides the one that issued the node's
	// certificate.
	if err := n.ReplaceTrust(bundle("lab", next, c.nodeIssuer)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, installstate.TrustFile))
	if err != nil || !strings.Contains(string(data), `"cluster": "lab"`) || strings.Count(string(data), "BEGIN CERTIFICATE") != 2 {
		t.Errorf("trust.json = %s (%v)", data, err)
	}
	again, err := LoadNodeCertificate(dir)
	if err != nil || again.Cluster() != "lab" || len(again.NodeIssuers()) != 2 || again.ClusterCA() != c.ca.Certificate {
		t.Fatalf("reloaded: %v", err)
	}
	// A certificate of the new node issuer is now the node's.
	renewed, _ := pki.IssueNode(next, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, now)
	if err := again.Replace(renewed.Certificate, renewed.Key, now); err != nil {
		t.Errorf("a certificate of the accepted node issuer: %v", err)
	}
	foreign, _ := pki.IssueNode(edge, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, now)
	if err := again.Replace(foreign.Certificate, foreign.Key, now); err == nil {
		t.Error("a certificate of another cluster's node issuer replaced the node's")
	}
}

func TestStatusReportsIssuedAt(t *testing.T) {
	s, _ := installedServer(t, section("", ""), false)
	withNodeCertificate(t, s)
	for _, c := range status(t, s).Certificates {
		if c.Name != client.NameNode {
			continue
		}
		if c.NotBefore == nil || c.IssuedAt == nil || !c.IssuedAt.AsTime().Equal(c.NotBefore.AsTime().Add(time.Hour)) {
			t.Errorf("node certificate: notBefore %v, issuedAt %v", c.NotBefore, c.IssuedAt)
		}
		return
	}
	t.Error("no node certificate reported")
}

// trustTransition is a trust bundle a rotation pushes, the one the node held before it and the
// node certificate the node serves when it arrives.
type trustTransition struct {
	name        string
	before, now *nodev1.TrustBundle
	node        pki.CertKey
}

// rotationTransitions are the trust pushes of a ca and a node-issuer rotation of cluster lab,
// as the rotation driver sends them, each with the node certificate the node serves by then.
func rotationTransitions(t *testing.T) []trustTransition {
	t.Helper()
	now := time.Now()
	s, err := clustersecrets.Generate("lab", "", now)
	if err != nil {
		t.Fatal(err)
	}
	bundle := func(nodeIssuers string) *nodev1.TrustBundle {
		if nodeIssuers == "" {
			var err error
			if nodeIssuers, err = s.NodeIssuerBundle(); err != nil {
				t.Fatal(err)
			}
		}
		return &nodev1.TrustBundle{ClusterCa: []byte(s.CABundle()), Cluster: "lab", NodeIssuer: []byte(nodeIssuers)}
	}
	issue := func() pki.CertKey {
		ca := s.NodeIssuer.Current.CertKey()
		cert, err := pki.IssueNode(ca, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, now)
		if err != nil {
			t.Fatal(err)
		}
		return cert
	}
	step := func(fs ...func() error) {
		for _, f := range fs {
			if err := f(); err != nil {
				t.Fatal(err)
			}
		}
	}
	var out []trustTransition
	for _, kind := range []clustersecrets.Target{{Cluster: "lab", Name: clustersecrets.TargetCA}, {Cluster: "lab", Name: clustersecrets.TargetNodeIssuer}} {
		applied := func() error { return s.RecordApplied(now) }
		phase := func(f func() error) func() error { return f }
		node, before := issue(), bundle("")
		step(func() error { return s.BeginRotation(kind, nil, now) })
		accept := bundle("")
		out = append(out, trustTransition{kind.Name + " accept", before, accept, node})
		step(applied, phase(s.SwitchRotation), applied, phase(s.RefreshRotation))
		node = issue()
		step(applied, phase(s.FinishRotation))
		// The node issuer's finish has the nodes accept the issuing node issuer alone.
		ca := s.NodeIssuer.Current.CertKey()
		out = append(out, trustTransition{kind.Name + " finish", accept, bundle(ca.Certificate), node})
		step(applied, phase(s.EndRotation))
	}
	return out
}

// writeTrustDir writes a chalkd directory with the node certificate, ca.crt of the cluster CAs of
// clusterCAs and trust.json of the trust bundle.
func writeTrustDir(t *testing.T, node pki.CertKey, clusterCAs, trust *nodev1.TrustBundle) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "chalkd")
	write(t, filepath.Join(dir, installstate.NodeCertificateFile), node.Certificate+node.Key)
	write(t, filepath.Join(dir, installstate.CAFile), string(clusterCAs.ClusterCa))
	file, err := installstate.TrustJSON(trust)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, installstate.TrustFile), string(file))
	return dir
}

// A node that stopped between writing trust.json and ca.crt holds the new node issuers with the old
// cluster CAs; in every phase of a rotation it still starts.
func TestTrustFileBeforeCAFileLoadsInEveryTransition(t *testing.T) {
	for _, tr := range rotationTransitions(t) {
		if _, err := LoadNodeCertificate(writeTrustDir(t, tr.node, tr.before, tr.now)); err != nil {
			t.Errorf("%s: trust.json of the new bundle with ca.crt of the old: %v", tr.name, err)
		}
		// The other order would leave the cluster CA's finish with a node that does not start.
		if _, err := LoadNodeCertificate(writeTrustDir(t, tr.node, tr.now, tr.before)); tr.name == "os-ca finish" && err == nil {
			t.Errorf("%s: ca.crt of the new bundle with trust.json of the old loads", tr.name)
		}
	}
}

// A write of ca.crt that fails after trust.json was written leaves a node that starts, and the
// trust it held in memory.
func TestReplaceTrustFailingBetweenTheWrites(t *testing.T) {
	for _, tr := range rotationTransitions(t) {
		dir := writeTrustDir(t, tr.node, tr.before, tr.before)
		n, err := LoadNodeCertificate(dir)
		if err != nil {
			t.Fatalf("%s: %v", tr.name, err)
		}
		n.write = func(path string, data []byte, perm fs.FileMode) error {
			if filepath.Base(path) == installstate.CAFile {
				return errors.New("no space left on device")
			}
			return atomicfile.WriteFile(path, data, perm)
		}
		if err := n.ReplaceTrust(tr.now); err == nil || isRefusedTrust(err) {
			t.Errorf("%s: ReplaceTrust = %v, want the failed write", tr.name, err)
		}
		if n.ClusterCA() != string(tr.before.ClusterCa) {
			t.Errorf("%s: a failed write changed the trust in memory", tr.name)
		}
		if _, err := LoadNodeCertificate(dir); err != nil {
			t.Errorf("%s: the node does not start after the failed write: %v", tr.name, err)
		}
	}
}

// A trust-only delivery or trust update that drops the node issuer the node's materials hold is
// refused before anything changes: the node would go on renewing node certificates with a node
// issuer its peers no longer accept.
func TestTrustRefusedWithoutTheHeldNodeIssuer(t *testing.T) {
	s, _ := installedServer(t, section("", ""), false)
	held := withNodeCertificate(t, s)
	clusterCA, err := testClusterCA()
	if err != nil {
		t.Fatal(err)
	}
	next, err := pki.NewNodeIssuer(clusterCA, "lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	bundle := func(nodeIssuers ...pki.CertKey) *nodev1.TrustBundle {
		var certs []string
		for _, ca := range nodeIssuers {
			certs = append(certs, ca.Certificate)
		}
		return &nodev1.TrustBundle{ClusterCa: []byte(clusterCA.Certificate), Cluster: "lab", NodeIssuer: []byte(pki.Bundle(certs...))}
	}
	// The node serves a certificate of the next node issuer, but its materials still hold the old
	// one.
	if err := s.Certificate.ReplaceTrust(bundle(next, held)); err != nil {
		t.Fatal(err)
	}
	renewed, _ := pki.IssueNode(next, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now())
	if err := s.Certificate.Replace(renewed.Certificate, renewed.Key, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := materials.Write(materialsDir(s.Paths.StateDir), labMaterials(t, true, "n1")); err != nil {
		t.Fatal(err)
	}
	before := s.Certificate.Trust()
	_, err = s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Trust: bundle(next)})
	if codeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "the node's materials hold the node issuer chalkos node issuer lab") {
		t.Fatalf("a trust bundle without the held node issuer: %v, want a refusal", err)
	}
	if got := s.Certificate.Trust(); string(got.NodeIssuer) != string(before.NodeIssuer) {
		t.Error("the refused delivery changed the trust")
	}
	_, err = s.UpdateTrust(context.Background(), &nodev1.UpdateTrustRequest{Trust: bundle(next)})
	if codeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "the node's materials hold the node issuer chalkos node issuer lab") {
		t.Fatalf("a trust update without the held node issuer: %v, want a refusal", err)
	}
	if got := s.Certificate.Trust(); string(got.NodeIssuer) != string(before.NodeIssuer) {
		t.Error("the refused trust update changed the trust")
	}
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Trust: bundle(next, held)}); err != nil {
		t.Errorf("a trust bundle with the held node issuer: %v", err)
	}
}
