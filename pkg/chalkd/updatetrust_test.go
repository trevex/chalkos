package chalkd

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/reason"
)

// TestUpdateTrust checks that a fenced admin's UpdateTrust stores a newer bundle and closes the
// connections it now refuses, keeps the node's newer lists against an older bundle, and is
// refused for another cluster, without a fence once the node holds one, and to a reader.
func TestUpdateTrust(t *testing.T) {
	s, _ := newTestServer(t, normal, vda)
	withNodeCertificate(t, s)
	osCA, err := testOSCA()
	if err != nil {
		t.Fatal(err)
	}
	cp2, err := pki.IssueNode(kubernetestest.NodeCA(t), pki.NodeNames{CommonName: "cp2"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cp2Cert, _ := pki.ParseCertificate([]byte(cp2.Certificate))
	// The daemon closes the connections of the peers check refuses; here cp2 holds one.
	s.CloseRefused = func(check func(*x509.Certificate) error) []string {
		if check(cp2Cert) != nil {
			return []string{"cp2 (1 connection)"}
		}
		return nil
	}
	adminPair, _ := adminOf(t, osCA)
	addr := serveTLS(t, s.Handler(), TLSConfig(s.Certificate.GetCertificate, s.Certificate.ClientCAs))
	admin := dial(t, addr, adminPair)
	defer admin.Close()

	cutoff := time.Now().Add(time.Minute)
	trust := kubernetestest.Trust(t)
	newer := withLists(trust, 4, revocationsOf(t, osCA, 13, clustersecrets.Revocation{Name: "cp2", IssuedBefore: cutoff}), retiredOf(t, osCA, 4))
	resp, err := admin.UpdateTrust(fencedCtx("lab/5"), &nodev1.UpdateTrustRequest{Trust: newer})
	if err != nil {
		t.Fatal(err)
	}
	if st := resp.State; st.GetRevocationsVersion() != 13 || st.GetRetiredVersion() != 4 || st.GetGeneration() != 4 || st.GetCluster() != "lab" {
		t.Errorf("state %v, want generation 4, revocations v13, retired v4", st)
	}
	if !slices.Equal(resp.Closed, []string{"cp2 (1 connection)"}) {
		t.Errorf("closed %v, want cp2's connection", resp.Closed)
	}
	if s.Certificate.CheckRevoked(cp2Cert) == nil {
		t.Error("the node does not refuse cp2")
	}

	older := withLists(trust, 3, revocationsOf(t, osCA, 12), retiredOf(t, osCA, 2))
	if resp, err = admin.UpdateTrust(fencedCtx("lab/5"), &nodev1.UpdateTrustRequest{Trust: older}); err != nil {
		t.Fatal(err)
	}
	if st := resp.State; st.GetRevocationsVersion() != 13 || st.GetRetiredVersion() != 4 || st.GetGeneration() != 4 {
		t.Errorf("an older bundle: state %v, want the node's newer one", st)
	}

	edgeCA, _ := pki.NewNodeCA(osCA, "edge", time.Now())
	edge := withLists(&nodev1.TrustBundle{OsCa: trust.OsCa, Cluster: "edge", NodeCa: []byte(edgeCA.Certificate)}, 9, revocationsOf(t, osCA, 14), retiredOf(t, osCA, 5))
	_, err = admin.UpdateTrust(fencedCtx("lab/5"), &nodev1.UpdateTrustRequest{Trust: edge})
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "the node belongs to cluster lab; ") {
		t.Errorf("another cluster's bundle: %v", err)
	}
	if _, err = admin.UpdateTrust(fencedCtx("lab/5"), &nodev1.UpdateTrustRequest{}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("no bundle: %v, want invalid_argument", err)
	}
	if _, err = admin.UpdateTrust(context.Background(), &nodev1.UpdateTrustRequest{Trust: newer}); !client.IsReason(err, reason.FenceRequired) {
		t.Errorf("without a fence: %v, want %s", err, reason.FenceRequired)
	}
	ck, err := pki.IssueClient(osCA, "reader", pki.RoleReader, time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	readerPair, _ := tls.X509KeyPair([]byte(ck.Certificate), []byte(ck.Key))
	reader := dial(t, addr, &readerPair)
	defer reader.Close()
	if _, err = reader.UpdateTrust(fencedCtx("lab/5"), &nodev1.UpdateTrustRequest{Trust: newer}); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("a reader: %v, want permission_denied", err)
	}
}

// TestApplyConfigTrustClosesRefusedConnections checks that a delivered trust bundle closes the
// connections its lists refuse, as UpdateTrust does.
func TestApplyConfigTrustClosesRefusedConnections(t *testing.T) {
	s, _ := installedServer(t, section("", ""), false)
	osCA, err := testOSCA()
	if err != nil {
		t.Fatal(err)
	}
	var checked bool
	s.CloseRefused = func(check func(*x509.Certificate) error) []string {
		checked = true
		return nil
	}
	_, admin := adminOf(t, osCA)
	b := withLists(s.Certificate.Trust(), 4, revocationsOf(t, osCA, 13), retiredOf(t, osCA, 4))
	if _, err := s.ApplyConfig(asCaller(admin), &nodev1.ApplyConfigRequest{Trust: b}); err != nil {
		t.Fatal(err)
	}
	if !checked {
		t.Error("the delivery closed no refused connection")
	}
}
