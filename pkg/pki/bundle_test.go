package pki

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseBundle(t *testing.T) {
	a, b := newTestCA(t), newTestCA(t)
	certs, err := ParseBundle(Bundle(a.Certificate, b.Certificate, a.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	first, _ := ParseCertificate([]byte(a.Certificate))
	second, _ := ParseCertificate([]byte(b.Certificate))
	if len(certs) != 2 || !certs[0].Equal(first) || !certs[1].Equal(second) {
		t.Errorf("parsed %d certificates, want a's and then b's", len(certs))
	}
	fps, err := Fingerprints(Bundle(b.Certificate, a.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fps, []string{Fingerprint(second.Raw), Fingerprint(first.Raw)}) {
		t.Errorf("fingerprints %v are not b's and a's", fps)
	}
	for name, bundle := range map[string]string{
		"empty":                         "",
		"a key":                         a.Certificate + a.Key,
		"text after":                    a.Certificate + "garbage",
		"text before":                   "garbage\n" + a.Certificate,
		"text between":                  a.Certificate + "garbage\n" + b.Certificate,
		"a broken block before another": "-----BEGIN CERTIFICATE-----\n" + a.Certificate,
		"a broken block":                "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n",
		"whitespace only":               "\n \n",
	} {
		_, err := ParseBundle(bundle)
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "BEGIN") {
			t.Errorf("%s: the error echoes the bundle: %v", name, err)
		}
	}
}

// TestVerifyNodeAgainstBundle checks that a node certificate verifies against a bundle holding its
// cluster CA among others, as nodes trust the cluster CAs while one rotates.
func TestVerifyNodeAgainstBundle(t *testing.T) {
	clusterCA, nodeIssuer := newTestNodeIssuer(t)
	otherOS, otherNodeIssuer := newTestNodeIssuer(t)
	node, err := IssueNode(nodeIssuer, NodeNames{CommonName: "w1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	for name, bundle := range map[string]string{
		"its cluster CA first":  Bundle(clusterCA.Certificate, otherOS.Certificate),
		"its cluster CA second": Bundle(otherOS.Certificate, clusterCA.Certificate),
	} {
		cred, err := VerifyNode(node.Certificate, node.Key, bundle, now)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if _, err := NodeFile(cred, bundle); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if err := ValidateNodeIssuer(nodeIssuer, bundle); err != nil {
			t.Errorf("%s: the node issuer: %v", name, err)
		}
	}
	if _, err := VerifyNode(node.Certificate, node.Key, otherOS.Certificate, now); err == nil {
		t.Error("verified against a bundle without its cluster CA")
	}
	if err := ValidateNodeIssuer(otherNodeIssuer, clusterCA.Certificate); err == nil {
		t.Error("another cluster CA's node issuer verified")
	}
	if _, err := VerifyNode(node.Certificate, node.Key, clusterCA.Certificate+node.Key, time.Time{}); err == nil {
		t.Error("verified against a bundle holding a key")
	}
}

func TestBundleLeavesOutRepeats(t *testing.T) {
	a, b, c := newTestCA(t), newTestCA(t), newTestCA(t)
	got := Bundle(a.Certificate, Bundle(b.Certificate, a.Certificate), c.Certificate+"\n\n", b.Certificate)
	if want := a.Certificate + b.Certificate + c.Certificate; got != want {
		t.Errorf("bundle of a, a and b, and c, b holds %d certificates, want a, b and c", strings.Count(got, "BEGIN"))
	}
	for name, bundle := range map[string]string{
		"after":   Bundle(a.Certificate, "garbage"),
		"before":  Bundle("garbage\n" + a.Certificate),
		"between": Bundle(a.Certificate+"garbage\n"+b.Certificate, c.Certificate),
	} {
		if _, err := ParseBundle(bundle); err == nil {
			t.Errorf("text %s the certificates: the bundle keeps no trace of it", name)
		}
	}
}

// TestValidateClusterCABundle checks that a bundle of cluster CAs holds self-signed roots alone.
func TestValidateClusterCABundle(t *testing.T) {
	clusterCA, nodeIssuer := newTestNodeIssuer(t)
	other, _ := newTestNodeIssuer(t)
	if certs, err := ValidateClusterCABundle(Bundle(clusterCA.Certificate, other.Certificate)); err != nil || len(certs) != 2 {
		t.Errorf("two roots: %v", err)
	}
	leaf, _ := IssueLeaf(clusterCA, Leaf{CommonName: "leaf", Client: true}, now)
	for name, bundle := range map[string]string{
		"a node issuer": Bundle(clusterCA.Certificate, nodeIssuer.Certificate),
		"a leaf":        Bundle(clusterCA.Certificate, leaf.Certificate),
	} {
		if _, err := ValidateClusterCABundle(bundle); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestParseCABundle checks that a bundle of CAs holds CA certificates alone, self-signed or not.
func TestParseCABundle(t *testing.T) {
	clusterCA, nodeIssuer := newTestNodeIssuer(t)
	if certs, err := ParseCABundle(Bundle(clusterCA.Certificate, nodeIssuer.Certificate)); err != nil || len(certs) != 2 {
		t.Errorf("a root and an intermediate: %d certificates, %v", len(certs), err)
	}
	leaf, _ := IssueLeaf(clusterCA, Leaf{CommonName: "leaf", Client: true}, now)
	for name, bundle := range map[string]string{
		"a leaf":            Bundle(clusterCA.Certificate, leaf.Certificate),
		"junk after a CA":   clusterCA.Certificate + "junk\n",
		"no certificate":    "",
		"a key beside a CA": clusterCA.Certificate + clusterCA.Key,
	} {
		if _, err := ParseCABundle(bundle); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
