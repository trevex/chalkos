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

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/atomicfile"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
)

// TestNodePeerOfAnotherClusterIsRefused checks the issuer binding: a node of cluster lab refuses a
// node peer whose certificate another cluster's node CA issued, although the same OS CA signed
// that node CA, and accepts its own cluster's nodes and the OS CA's clients as before.
func TestNodePeerOfAnotherClusterIsRefused(t *testing.T) {
	c := newCreds(t)
	s, _ := newTestServer(t, normal, vda)
	writeIdentity(t, s, "{}")
	var err error
	if s.Certificate, err = LoadNodeCertificate(nodeCertificateDir(t, c)); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	dbA, err := pki.NewNodeCA(c.ca, "db-a", now)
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
		"a node of lab": {pairOf(c.nodeCA, "cp2"), connect.CodePermissionDenied},
		"an admin":      {c.clients[pki.RoleAdmin], 0},
	} {
		conn := dial(t, addr, tc.cert)
		if got := call(conn, "Info"); got != tc.want {
			t.Errorf("%s: Info answers %v, want %v", name, got, tc.want)
		}
		conn.Close()
	}
	want := "rejected peer cp9 (issuer chalkos node CA db-a " + now.UTC().Format("2006-01") + "): a node of cluster lab must present a certificate from node CA lab"
	if !strings.Contains(logged.String(), want) {
		t.Errorf("the log %q lacks %q", logged.String(), want)
	}
}

// TestTrustBundleIsKeptOnState checks that a trust bundle is written to STATE, ca.crt for the OS
// CAs and trust.json for the cluster and its node CAs, and that one naming another cluster, or
// none of whose node CAs issued the node's certificate, is refused.
func TestTrustBundleIsKeptOnState(t *testing.T) {
	c := newCreds(t)
	dir := nodeCertificateDir(t, c)
	n, err := LoadNodeCertificate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n.Cluster() != "lab" || len(n.NodeCAs()) != 1 {
		t.Fatalf("loaded cluster %q with %d node CAs", n.Cluster(), len(n.NodeCAs()))
	}
	now := time.Now()
	next, _ := pki.NewNodeCA(c.ca, "lab", now)
	edge, _ := pki.NewNodeCA(c.ca, "edge", now)
	bundle := func(cluster string, nodeCAs ...pki.CertKey) *nodev1.TrustBundle {
		var certs []string
		for _, ca := range nodeCAs {
			certs = append(certs, ca.Certificate)
		}
		return &nodev1.TrustBundle{OsCa: []byte(c.ca.Certificate), Cluster: cluster, NodeCa: []byte(pki.Bundle(certs...))}
	}
	for name, tc := range map[string]struct {
		b    *nodev1.TrustBundle
		want string
	}{
		"another cluster":                 {bundle("edge", edge), "the node belongs to cluster lab; a node moves to another cluster by a reinstall"},
		"a node CA naming another":        {bundle("lab", edge), "is not one of cluster lab"},
		"a node CA that did not issue it": {bundle("lab", next), "the node CA of the trust bundle does not issue this node's certificate"},
		"no cluster":                      {bundle("", c.nodeCA), "names no cluster"},
	} {
		if err := n.ReplaceTrust(tc.b); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	// The new node CA of a rotation is trusted besides the one that issued the node's certificate.
	if err := n.ReplaceTrust(bundle("lab", next, c.nodeCA)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, TrustFile))
	if err != nil || !strings.Contains(string(data), `"cluster": "lab"`) || strings.Count(string(data), "BEGIN CERTIFICATE") != 2 {
		t.Errorf("trust.json = %s (%v)", data, err)
	}
	again, err := LoadNodeCertificate(dir)
	if err != nil || again.Cluster() != "lab" || len(again.NodeCAs()) != 2 || again.OSCA() != c.ca.Certificate {
		t.Fatalf("reloaded: %v", err)
	}
	// A certificate of the new node CA is now the node's.
	renewed, _ := pki.IssueNode(next, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, now)
	if err := again.Replace(renewed.Certificate, renewed.Key, now); err != nil {
		t.Errorf("a certificate of the accepted node CA: %v", err)
	}
	foreign, _ := pki.IssueNode(edge, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, now)
	if err := again.Replace(foreign.Certificate, foreign.Key, now); err == nil {
		t.Error("a certificate of another cluster's node CA replaced the node's")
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

// rotationTransitions are the trust pushes of an os-ca and a node-ca rotation of cluster lab,
// as the rotation driver sends them, each with the node certificate the node serves by then.
func rotationTransitions(t *testing.T) []trustTransition {
	t.Helper()
	now := time.Now()
	s, err := clustersecrets.Generate(now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddCluster("lab", "", now); err != nil {
		t.Fatal(err)
	}
	bundle := func(nodeCAs string) *nodev1.TrustBundle {
		if nodeCAs == "" {
			var err error
			if nodeCAs, err = s.NodeCABundle("lab"); err != nil {
				t.Fatal(err)
			}
		}
		return &nodev1.TrustBundle{OsCa: []byte(s.OSCABundle()), Cluster: "lab", NodeCa: []byte(nodeCAs)}
	}
	issue := func() pki.CertKey {
		ca, err := s.NodeCAOf("lab")
		if err != nil {
			t.Fatal(err)
		}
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
	for _, kind := range []clustersecrets.Target{{Name: clustersecrets.TargetOSCA}, {Cluster: "lab", Name: clustersecrets.TargetNodeCA}} {
		cluster := kind.Cluster
		applied := func() error { return s.RecordApplied(cluster, now) }
		phase := func(f func(string) error) func() error { return func() error { return f(cluster) } }
		node, before := issue(), bundle("")
		step(func() error { return s.BeginRotation(kind, nil, now) })
		accept := bundle("")
		out = append(out, trustTransition{kind.Name + " accept", before, accept, node})
		step(applied, phase(s.SwitchRotation), applied, phase(s.RefreshRotation))
		node = issue()
		step(applied, phase(s.FinishRotation))
		// The node CA's finish has the nodes accept the issuing node CA alone.
		ca, err := s.NodeCAOf("lab")
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, trustTransition{kind.Name + " finish", accept, bundle(ca.Certificate), node})
		step(applied, phase(s.EndRotation))
	}
	return out
}

// writeTrustDir writes a chalkd directory with the node certificate, ca.crt of the OS CAs of
// osCAs and trust.json of the trust bundle.
func writeTrustDir(t *testing.T, node pki.CertKey, osCAs, trust *nodev1.TrustBundle) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "chalkd")
	write(t, filepath.Join(dir, NodeCertificateFile), node.Certificate+node.Key)
	write(t, filepath.Join(dir, CAFile), string(osCAs.OsCa))
	file, err := TrustFileOf(trust)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, TrustFile), string(file))
	return dir
}

// A node that stopped between writing trust.json and ca.crt holds the new node CAs with the old
// OS CAs; in every phase of a rotation it still starts.
func TestTrustFileBeforeCAFileLoadsInEveryTransition(t *testing.T) {
	for _, tr := range rotationTransitions(t) {
		if _, err := LoadNodeCertificate(writeTrustDir(t, tr.node, tr.before, tr.now)); err != nil {
			t.Errorf("%s: trust.json of the new bundle with ca.crt of the old: %v", tr.name, err)
		}
		// The other order would leave the OS CA's finish with a node that does not start.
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
			if filepath.Base(path) == CAFile {
				return errors.New("no space left on device")
			}
			return atomicfile.WriteFile(path, data, perm)
		}
		if err := n.ReplaceTrust(tr.now); err == nil || isRefusedTrust(err) {
			t.Errorf("%s: ReplaceTrust = %v, want the failed write", tr.name, err)
		}
		if n.OSCA() != string(tr.before.OsCa) {
			t.Errorf("%s: a failed write changed the trust in memory", tr.name)
		}
		if _, err := LoadNodeCertificate(dir); err != nil {
			t.Errorf("%s: the node does not start after the failed write: %v", tr.name, err)
		}
	}
}

// A trust-only delivery or trust update that drops the node CA the node's materials hold is
// refused before anything changes: the node would go on renewing node certificates with a node CA
// its peers no longer accept.
func TestTrustRefusedWithoutTheHeldNodeCA(t *testing.T) {
	s, _ := installedServer(t, section("", ""), false)
	held := withNodeCertificate(t, s)
	osCA, err := kubernetestest.OSCA()
	if err != nil {
		t.Fatal(err)
	}
	next, err := pki.NewNodeCA(osCA, "lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	bundle := func(nodeCAs ...pki.CertKey) *nodev1.TrustBundle {
		var certs []string
		for _, ca := range nodeCAs {
			certs = append(certs, ca.Certificate)
		}
		return &nodev1.TrustBundle{OsCa: []byte(osCA.Certificate), Cluster: "lab", NodeCa: []byte(pki.Bundle(certs...))}
	}
	// The node serves a certificate of the next node CA, but its materials still hold the old one.
	if err := s.Certificate.ReplaceTrust(bundle(next, held)); err != nil {
		t.Fatal(err)
	}
	renewed, _ := pki.IssueNode(next, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now())
	if err := s.Certificate.Replace(renewed.Certificate, renewed.Key, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := materials.Write(materialsDir(s.Paths.StateDir), kubernetestest.Materials(t, k8s.KindControlPlane, "n1")); err != nil {
		t.Fatal(err)
	}
	before := s.Certificate.Trust()
	_, err = s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Trust: bundle(next)})
	if codeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "the node's materials hold the node CA chalkos node CA lab") {
		t.Fatalf("a trust bundle without the held node CA: %v, want a refusal", err)
	}
	if got := s.Certificate.Trust(); string(got.NodeCa) != string(before.NodeCa) {
		t.Error("the refused delivery changed the trust")
	}
	_, err = s.UpdateTrust(context.Background(), &nodev1.UpdateTrustRequest{Trust: bundle(next)})
	if codeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "the node's materials hold the node CA chalkos node CA lab") {
		t.Fatalf("a trust update without the held node CA: %v, want a refusal", err)
	}
	if got := s.Certificate.Trust(); string(got.NodeCa) != string(before.NodeCa) {
		t.Error("the refused trust update changed the trust")
	}
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Trust: bundle(next, held)}); err != nil {
		t.Errorf("a trust bundle with the held node CA: %v", err)
	}
}
