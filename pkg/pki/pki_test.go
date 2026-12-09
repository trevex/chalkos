package pki

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"net"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)

func newTestCA(t *testing.T) CertKey {
	t.Helper()
	ca, err := NewCA("chalkos cluster CA", now)
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func pool(t *testing.T, ca CertKey) *x509.CertPool {
	t.Helper()
	cert, err := ParseCertificate([]byte(ca.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	p := x509.NewCertPool()
	p.AddCert(cert)
	return p
}

func TestNewCA(t *testing.T) {
	ca := newTestCA(t)
	cert, _, err := ca.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if !cert.IsCA || cert.Subject.CommonName != "chalkos cluster CA" {
		t.Errorf("CA = %+v", cert.Subject)
	}
	if got := cert.NotAfter.Sub(now); got != CAValidity {
		t.Errorf("CA valid for %v after now, want %v", got, CAValidity)
	}
}

func TestNewCAFor(t *testing.T) {
	lifetime := 5 * 365 * 24 * time.Hour
	ca, err := NewCAFor("acmedb replication", []string{"acme"}, 0, lifetime, now)
	if err != nil {
		t.Fatal(err)
	}
	cert, key, err := ca.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if !cert.IsCA || cert.Subject.CommonName != "acmedb replication" || len(cert.Subject.Organization) != 1 || cert.Subject.Organization[0] != "acme" {
		t.Errorf("CA subject = %+v", cert.Subject)
	}
	if got := cert.NotAfter.Sub(now); got != lifetime {
		t.Errorf("CA valid for %v after now, want %v", got, lifetime)
	}
	if key.Curve != elliptic.P256() {
		t.Errorf("key curve = %v, want P-256", key.Curve.Params().Name)
	}
	if cert.MaxPathLen != 0 || !cert.MaxPathLenZero {
		t.Errorf("MaxPathLen = %d (zero %v), want 0: the CA issues leaves alone", cert.MaxPathLen, cert.MaxPathLenZero)
	}
}

func TestIssueClient(t *testing.T) {
	ca := newTestCA(t)
	client, err := IssueClient(ca, "admin", RoleAdmin, LeafValidity, now)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, err := client.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: pool(t, ca), CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Errorf("client certificate does not verify: %v", err)
	}
	if role, ok := RoleOf(cert); !ok || role != RoleAdmin {
		t.Errorf("role = %q, %v; want admin", role, ok)
	}
	if got := cert.NotAfter.Sub(now); got != LeafValidity {
		t.Errorf("client valid for %v after now, want %v", got, LeafValidity)
	}
	if _, err := IssueClient(ca, "x", "root", LeafValidity, now); err == nil {
		t.Error("issued a certificate for an unknown role")
	}
	if _, err := IssueClient(ca, "x", RoleReader, 0, now); err == nil {
		t.Error("issued a client certificate without a validity")
	}
	short, err := IssueClient(ca, "chalkctl", RoleAdmin, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if cert, _, _ := short.Parse(); cert.NotAfter.Sub(now) != time.Hour {
		t.Errorf("an hour's certificate ends %v after now", cert.NotAfter.Sub(now))
	}
}

func TestIssueNode(t *testing.T) {
	clusterCA, nodeIssuer := newTestNodeIssuer(t)
	names := NodeNames{CommonName: "w1", DNSNames: []string{"w1", "w1.lan"}, IPs: []net.IP{net.ParseIP("10.0.0.21")}}
	node, err := IssueNode(nodeIssuer, names, now)
	if err != nil {
		t.Fatal(err)
	}
	cred, err := VerifyNode(node.Certificate, node.Key, clusterCA.Certificate, now)
	if err != nil {
		t.Fatal(err)
	}
	cert := cred.Leaf
	for _, name := range []string{"w1", "w1.lan", "10.0.0.21"} {
		if err := cert.VerifyHostname(name); err != nil {
			t.Errorf("node certificate not valid for %s: %v", name, err)
		}
	}
	if !NamesOf(cert).Equal(names) || cert.Subject.CommonName != "w1" {
		t.Errorf("names = %+v, want %+v", NamesOf(cert), names)
	}
	if got := cert.NotAfter.Sub(now); got != LeafValidity {
		t.Errorf("node certificate valid for %v after now, want %v", got, LeafValidity)
	}
	if role, ok := RoleOf(cert); ok {
		t.Errorf("a node certificate grants the client role %s through its Organization", role)
	}
	// The chain is what chalkd presents: without the node issuer's certificate the root alone does
	// not verify it.
	if _, err := cert.Verify(x509.VerifyOptions{Roots: pool(t, clusterCA), CurrentTime: now}); err == nil {
		t.Error("the node certificate verifies against the cluster CA without the node issuer")
	}

	if _, err := IssueNode(clusterCA, names, now); err == nil {
		t.Error("the cluster CA issued a node certificate")
	}
	if _, err := IssueNode(nodeIssuer, NodeNames{DNSNames: []string{"w1"}}, now); err == nil {
		t.Error("issued a node certificate without a name")
	}

	// The node issuer's end caps the node certificate.
	late := now.Add(NodeIssuerValidity - 24*time.Hour)
	capped, err := IssueNode(nodeIssuer, names, late)
	if err != nil {
		t.Fatal(err)
	}
	cappedCert, _, _ := capped.Parse()
	caCert, _ := ParseCertificate([]byte(nodeIssuer.Certificate))
	if !cappedCert.NotAfter.Equal(caCert.NotAfter) {
		t.Errorf("node certificate ends %v, after the node issuer's %v", cappedCert.NotAfter, caCert.NotAfter)
	}
}

func TestVerifyNode(t *testing.T) {
	clusterCA, nodeIssuer := newTestNodeIssuer(t)
	node, err := IssueNode(nodeIssuer, NodeNames{CommonName: "w1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	other, err := IssueNode(nodeIssuer, NodeNames{CommonName: "w2"}, now)
	if err != nil {
		t.Fatal(err)
	}
	otherOS, _ := newTestNodeIssuer(t)
	leafOnly, _, _ := strings.Cut(node.Certificate, "-----END CERTIFICATE-----\n")
	leafOnly += "-----END CERTIFICATE-----\n"
	expired := now.Add(2 * LeafValidity)
	// A leaf the cluster CA issued itself, followed by a valid node issuer it was not signed by.
	rootIssued, err := IssueLeaf(clusterCA, Leaf{CommonName: "w1", Organization: []string{string(RoleNode)}, DNSNames: []string{"w1"}, Server: true, Client: true}, now)
	if err != nil {
		t.Fatal(err)
	}
	nodeIssuerOnly, _, _ := strings.Cut(strings.TrimPrefix(node.Certificate, leafOnly), "-----END CERTIFICATE-----\n")
	nodeIssuerOnly += "-----END CERTIFICATE-----\n"
	for name, tc := range map[string]struct {
		chain, key, root string
		at               time.Time
	}{
		"another node's key":                         {node.Certificate, other.Key, clusterCA.Certificate, now},
		"another cluster CA":                         {node.Certificate, node.Key, otherOS.Certificate, now},
		"without the node issuer":                    {leafOnly, node.Key, clusterCA.Certificate, now},
		"expired at that time":                       {node.Certificate, node.Key, clusterCA.Certificate, expired},
		"not signed by the node issuer that follows": {rootIssued.Certificate + nodeIssuerOnly, rootIssued.Key, clusterCA.Certificate, now},
	} {
		_, err := VerifyNode(tc.chain, tc.key, tc.root, tc.at)
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "PRIVATE KEY") {
			t.Errorf("%s: the error holds the key", name)
		}
	}
	// Without a time the dates are not checked.
	if _, err := VerifyNode(node.Certificate, node.Key, clusterCA.Certificate, time.Time{}); err != nil {
		t.Errorf("without a time: %v", err)
	}
}

func TestRenewAt(t *testing.T) {
	cert := &x509.Certificate{NotBefore: now, NotAfter: now.Add(300 * 24 * time.Hour)}
	if got, want := RenewAt(cert), now.Add(200*24*time.Hour); !got.Equal(want) {
		t.Errorf("RenewAt = %v, want %v", got, want)
	}
}

func TestSelfSigned(t *testing.T) {
	c, err := SelfSigned("chalkd", now)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, err := c.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if fp := Fingerprint(cert.Raw); !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(fp) {
		t.Errorf("fingerprint = %q", fp)
	}
}

func TestParseRejectsForeignKey(t *testing.T) {
	a, b := newTestCA(t), newTestCA(t)
	if _, _, err := (CertKey{Certificate: a.Certificate, Key: b.Key}).Parse(); err == nil {
		t.Error("accepted a key that belongs to another certificate")
	}
}

func TestParseRefusesOtherCurves(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template, err := newTemplate("P-384", nil, now, CAValidity)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM, err := EncodeKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := (CertKey{Certificate: EncodeCertificate(der), Key: keyPEM}).Parse(); err == nil {
		t.Error("accepted a P-384 key; chalkos keys are P-256")
	}
}

func TestFirstCertificate(t *testing.T) {
	ca := newTestCA(t)
	cert, err := FirstCertificate([]byte(ca.Key + ca.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	if cert.Subject.CommonName != "chalkos cluster CA" {
		t.Errorf("FirstCertificate() = %s, want the CA's certificate", cert.Subject)
	}
	if _, err := FirstCertificate([]byte(ca.Key)); err == nil {
		t.Error("found a certificate in a key")
	}
}

func TestNormalizeFingerprint(t *testing.T) {
	want := "ab01cd"
	for _, in := range []string{"ab01cd", "AB:01:CD", " sha256:ab 01 cd ", "SHA256:AB01CD"} {
		if got := NormalizeFingerprint(in); got != want {
			t.Errorf("NormalizeFingerprint(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAllows(t *testing.T) {
	for _, c := range []struct {
		role, need Role
		want       bool
	}{
		{RoleAdmin, RoleAdmin, true},
		{RoleAdmin, RoleReader, true},
		{RoleOperator, RoleOperator, true},
		{RoleOperator, RoleAdmin, false},
		{RoleReader, RoleReader, true},
		{RoleReader, RoleOperator, false},
		{RoleNode, RoleReader, false},
		{"", RoleReader, false},
		{RoleReader, RoleNode, false},
		{RoleReader, "", false},
		{RoleAdmin, "admn", false},
		{RoleNode, RoleNode, true},
		{RoleAdmin, RoleNode, false},
		{"", RoleNode, false},
		{RoleNode, RoleAdmin, false},
	} {
		if got := c.role.Allows(c.need); got != c.want {
			t.Errorf("Allows(%q, %q) = %v, want %v", c.role, c.need, got, c.want)
		}
	}
}

func TestIssueLeaf(t *testing.T) {
	ca := newTestCA(t)
	ck, err := IssueLeaf(ca, Leaf{
		CommonName:   "system:node:w1",
		Organization: []string{"system:nodes"},
		DNSNames:     []string{"w1"},
		IPs:          []net.IP{net.ParseIP("10.0.0.21")},
		Server:       true,
		Client:       true,
		Validity:     time.Hour,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, err := ck.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: pool(t, ca), CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
		t.Errorf("does not verify against the CA: %v", err)
	}
	if cert.Subject.CommonName != "system:node:w1" || strings.Join(cert.Subject.Organization, ",") != "system:nodes" ||
		strings.Join(cert.DNSNames, ",") != "w1" || len(cert.IPAddresses) != 1 || !cert.IPAddresses[0].Equal(net.ParseIP("10.0.0.21")) {
		t.Errorf("subject %v, DNS %v, IPs %v", cert.Subject, cert.DNSNames, cert.IPAddresses)
	}
	if len(cert.ExtKeyUsage) != 2 || cert.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth || cert.ExtKeyUsage[1] != x509.ExtKeyUsageClientAuth {
		t.Errorf("extended key usages %v", cert.ExtKeyUsage)
	}
	if !cert.NotAfter.Equal(now.Add(time.Hour).Truncate(time.Second)) {
		t.Errorf("expires %v", cert.NotAfter)
	}
	if _, err := IssueLeaf(ca, Leaf{CommonName: "x"}, now); err == nil {
		t.Error("issued a certificate without a usage")
	}
}

func TestLeafDoesNotPredateCA(t *testing.T) {
	ca := newTestCA(t)
	// A CA made just now, as openssl makes one without backdating.
	caCert, _, _ := ca.Parse()
	leaf, err := IssueLeaf(ca, Leaf{CommonName: "early", Client: true}, caCert.NotBefore)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, _ := leaf.Parse()
	if cert.NotBefore.Before(caCert.NotBefore) {
		t.Errorf("leaf starts %v, before its CA at %v", cert.NotBefore, caCert.NotBefore)
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: pool(t, ca), CurrentTime: cert.NotBefore, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Errorf("does not verify at its start: %v", err)
	}
}

func TestValidateCARequiresCertSign(t *testing.T) {
	if err := ValidateCA(caWithoutCertSign(t)); err == nil {
		t.Error("accepted a CA certificate without the certificate signing key usage")
	}
	if err := ValidateCA(newTestCA(t)); err != nil {
		t.Errorf("rejected a CA: %v", err)
	}
}

// TestValidateCARequiresOneCertificate checks that a CA's certificate field holds one PEM
// certificate and nothing else.
func TestValidateCARequiresOneCertificate(t *testing.T) {
	ca, other := newTestCA(t), newTestCA(t)
	for name, certificate := range map[string]string{
		"leading text":     "issued by hand\n" + ca.Certificate,
		"trailing text":    ca.Certificate + "issued by hand\n",
		"two certificates": ca.Certificate + other.Certificate,
	} {
		if err := ValidateCA(CertKey{Certificate: certificate, Key: ca.Key}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// caWithoutCertSign is a CA certificate that lacks the certificate signing key usage.
func caWithoutCertSign(t *testing.T) CertKey {
	t.Helper()
	template, err := newTemplate("no cert sign", nil, now, CAValidity)
	if err != nil {
		t.Fatal(err)
	}
	template.IsCA = true
	template.BasicConstraintsValid = true
	template.KeyUsage = x509.KeyUsageCRLSign
	ca, err := selfSign(template)
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func TestIssueFromExpiredCA(t *testing.T) {
	for name, created := range map[string]time.Time{
		"expired a day ago":        now.Add(-CAValidity - 24*time.Hour),
		"expired half an hour ago": now.Add(-CAValidity - 30*time.Minute),
	} {
		ca, err := NewCA("old CA", created)
		if err != nil {
			t.Fatal(err)
		}
		caCert, _, _ := ca.Parse()
		_, err = IssueLeaf(ca, Leaf{CommonName: "late", Client: true}, now)
		if err == nil {
			t.Errorf("%s: issued a certificate", name)
			continue
		}
		if !strings.Contains(err.Error(), caCert.NotAfter.UTC().Format(time.RFC3339)) {
			t.Errorf("%s: error %q does not name the CA's expiry", name, err)
		}
		if strings.Contains(err.Error(), "PRIVATE KEY") {
			t.Errorf("%s: error contains a key", name)
		}
	}
}

// newTestNodeIssuer returns a cluster CA and a node issuer it issued.
func newTestNodeIssuer(t *testing.T) (clusterCA, nodeIssuer CertKey) {
	t.Helper()
	clusterCA, err := NewClusterCA("lab", now)
	if err != nil {
		t.Fatal(err)
	}
	if nodeIssuer, err = NewNodeIssuer(clusterCA, "lab", now); err != nil {
		t.Fatal(err)
	}
	return clusterCA, nodeIssuer
}

// signWith issues a certificate from ca as the template says, bypassing the checks of the
// package's issuers, as a holder of ca's key could.
func signWith(t *testing.T, ca CertKey, template *x509.Certificate) CertKey {
	t.Helper()
	full, err := newTemplate(template.Subject.CommonName, template.Subject.Organization, now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	full.ExtKeyUsage, full.KeyUsage = template.ExtKeyUsage, template.KeyUsage|x509.KeyUsageDigitalSignature
	full.IsCA, full.BasicConstraintsValid, full.MaxPathLenZero = template.IsCA, template.BasicConstraintsValid, template.MaxPathLenZero
	ck, err := issue(ca, full, now)
	if err != nil {
		t.Fatal(err)
	}
	return ck
}

func verifyChain(t *testing.T, clusterCA CertKey, leaf CertKey, intermediates []CertKey, usage x509.ExtKeyUsage) ([][]*x509.Certificate, error) {
	t.Helper()
	cert, err := ParseCertificate([]byte(leaf.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	inter := x509.NewCertPool()
	for _, i := range intermediates {
		c, err := ParseCertificate([]byte(i.Certificate))
		if err != nil {
			t.Fatal(err)
		}
		inter.AddCert(c)
	}
	return cert.Verify(x509.VerifyOptions{Roots: pool(t, clusterCA), Intermediates: inter, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{usage}})
}

func TestNodeIssuer(t *testing.T) {
	clusterCA, nodeIssuer := newTestNodeIssuer(t)
	cert, _, err := nodeIssuer.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if !IsNodeIssuer(cert) || cert.Subject.CommonName != "chalkos node issuer lab 2026-10" {
		t.Errorf("node issuer = %s, IsNodeIssuer %v", cert.Subject, IsNodeIssuer(cert))
	}
	if got := cert.NotAfter.Sub(now); got != NodeIssuerValidity {
		t.Errorf("node issuer valid for %v after now, want %v", got, NodeIssuerValidity)
	}
	if root, _ := ParseCertificate([]byte(clusterCA.Certificate)); IsNodeIssuer(root) {
		t.Error("the cluster CA counts as a node issuer")
	}

	// The cluster CA's own end is the node issuer's: it never outlives the root.
	late := now.Add(CAValidity - 24*time.Hour)
	capped, err := NewNodeIssuer(clusterCA, "lab", late)
	if err != nil {
		t.Fatal(err)
	}
	cappedCert, _ := ParseCertificate([]byte(capped.Certificate))
	root, _ := ParseCertificate([]byte(clusterCA.Certificate))
	if !cappedCert.NotAfter.Equal(root.NotAfter) {
		t.Errorf("node issuer issued a day before the cluster CA expires ends %v, want the cluster CA's %v", cappedCert.NotAfter, root.NotAfter)
	}

	// A CA that issues leaves only cannot issue a node issuer.
	leafCA := newTestCA(t)
	sub, err := NewNodeIssuer(leafCA, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	leaf := signWith(t, sub, &x509.Certificate{Subject: pkix.Name{CommonName: "n1"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
	if _, err := verifyChain(t, leafCA, leaf, []CertKey{sub}, x509.ExtKeyUsageServerAuth); err == nil {
		t.Error("a leaf CA's intermediate verifies")
	}
}

// TestNodeIssuerKeyUsages checks that whatever the node issuer's key signs verifies for TLS servers
// and clients alone, and that it cannot create a CA of its own.
func TestNodeIssuerKeyUsages(t *testing.T) {
	clusterCA, nodeIssuer := newTestNodeIssuer(t)
	for _, tc := range []struct {
		name  string
		leaf  []x509.ExtKeyUsage
		usage x509.ExtKeyUsage
		ok    bool
	}{
		{"server", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, x509.ExtKeyUsageServerAuth, true},
		{"client", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, x509.ExtKeyUsageClientAuth, true},
		{"code signing", []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}, x509.ExtKeyUsageCodeSigning, false},
		{"email", []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}, x509.ExtKeyUsageEmailProtection, false},
		{"any usage asked as code signing", []x509.ExtKeyUsage{x509.ExtKeyUsageAny}, x509.ExtKeyUsageCodeSigning, false},
		{"no usage asked as time stamping", nil, x509.ExtKeyUsageTimeStamping, false},
	} {
		leaf := signWith(t, nodeIssuer, &x509.Certificate{Subject: pkix.Name{CommonName: "n1"}, ExtKeyUsage: tc.leaf})
		_, err := verifyChain(t, clusterCA, leaf, []CertKey{nodeIssuer}, tc.usage)
		if (err == nil) != tc.ok {
			t.Errorf("%s: verify = %v, want ok %v", tc.name, err, tc.ok)
		}
	}

	sub := signWith(t, nodeIssuer, &x509.Certificate{Subject: pkix.Name{CommonName: "sub CA"}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign})
	leaf := signWith(t, sub, &x509.Certificate{Subject: pkix.Name{CommonName: "n1"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	if _, err := verifyChain(t, clusterCA, leaf, []CertKey{nodeIssuer, sub}, x509.ExtKeyUsageClientAuth); err == nil {
		t.Error("a certificate of a CA the node issuer issued verifies")
	}
}

func TestClientRole(t *testing.T) {
	clusterCA, nodeIssuer := newTestNodeIssuer(t)
	for _, tc := range []struct {
		name         string
		ca           CertKey
		organization []string
		role         Role
		ok           bool
	}{
		{"admin from the cluster CA", clusterCA, []string{string(RoleAdmin)}, RoleAdmin, true},
		{"reader from the cluster CA", clusterCA, []string{string(RoleReader)}, RoleReader, true},
		{"node organization from the cluster CA", clusterCA, []string{string(RoleNode)}, "", false},
		{"no organization from the cluster CA", clusterCA, nil, "", false},
		{"admin from the node issuer", nodeIssuer, []string{string(RoleAdmin)}, RoleNode, true},
		{"operator and reader from the node issuer", nodeIssuer, []string{string(RoleOperator), string(RoleReader)}, RoleNode, true},
		{"no organization from the node issuer", nodeIssuer, nil, RoleNode, true},
	} {
		leaf := signWith(t, tc.ca, &x509.Certificate{Subject: pkix.Name{CommonName: "c", Organization: tc.organization}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
		chains, err := verifyChain(t, clusterCA, leaf, []CertKey{nodeIssuer}, x509.ExtKeyUsageClientAuth)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if role, ok := ClientRole(chains); role != tc.role || ok != tc.ok {
			t.Errorf("%s: role %q, %v; want %q, %v", tc.name, role, ok, tc.role, tc.ok)
		}
	}
	if _, ok := ClientRole(nil); ok {
		t.Error("a client without a verified chain has a role")
	}
}

// A client of a new cluster CA that presents the CA's cross certificate verifies through the old
// cluster CA as well; it keeps its role and does not pass for a node.
func TestClientRoleThroughACrossCertificate(t *testing.T) {
	old, err := NewClusterCA("lab", now)
	if err != nil {
		t.Fatal(err)
	}
	next, err := NewClusterCA("lab", now)
	if err != nil {
		t.Fatal(err)
	}
	cross, err := CrossSign(old, next.Certificate, 2, now)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := IssueClient(next, "grafana", RoleReader, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := ParseCertificate([]byte(reader.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	crossCert, err := ParseCertificate([]byte(cross))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	for _, ca := range []CertKey{old, next} {
		c, _, _ := ca.Parse()
		roots.AddCert(c)
	}
	chains, err := VerifyClient([]*x509.Certificate{leaf, crossCert}, roots, now)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(chains, func(c []*x509.Certificate) bool { return len(c) == 3 }) {
		t.Fatalf("no chain through the cross certificate: %d chains", len(chains))
	}
	if role, ok := ClientRole(chains); role != RoleReader || !ok {
		t.Errorf("role %q, %v; want reader", role, ok)
	}
}

// TestEveryIssuerBackdatesByClockSkew checks what IssuedAt relies on: every issuer starts a
// certificate exactly clockSkew before it signs it, so NotBefore plus clockSkew is the signing
// time.
func TestEveryIssuerBackdatesByClockSkew(t *testing.T) {
	made := now.Add(-2 * time.Hour)
	clusterCA, err := NewClusterCA("lab", made)
	if err != nil {
		t.Fatal(err)
	}
	nodeIssuer, err := NewNodeIssuer(clusterCA, "lab", made)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issuers := map[string]func() (string, error){
		"NewClusterCA": func() (string, error) { c, err := NewClusterCA("lab", now); return c.Certificate, err },
		"NewCA":        func() (string, error) { c, err := NewCA("ca", now); return c.Certificate, err },
		"NewCAFor": func() (string, error) {
			c, err := NewCAFor("ca", []string{"o"}, 0, time.Hour*24, now)
			return c.Certificate, err
		},
		"NewNodeIssuer": func() (string, error) { c, err := NewNodeIssuer(clusterCA, "lab", now); return c.Certificate, err },
		"ResignNodeIssuer": func() (string, error) {
			c, err := ResignNodeIssuer(clusterCA, nodeIssuer, now)
			return c.Certificate, err
		},
		"IssueNode": func() (string, error) {
			c, err := IssueNode(nodeIssuer, NodeNames{CommonName: "n1"}, now)
			return c.Certificate, err
		},
		"SignNode": func() (string, error) {
			return SignNode(nodeIssuer, NodeNames{CommonName: "n1"}, &key.PublicKey, now)
		},
		"IssueLeaf": func() (string, error) {
			c, err := IssueLeaf(clusterCA, Leaf{CommonName: "l", Client: true}, now)
			return c.Certificate, err
		},
		"IssueClient": func() (string, error) {
			c, err := IssueClient(clusterCA, "admin", RoleAdmin, time.Hour, now)
			return c.Certificate, err
		},
		"SelfSigned": func() (string, error) { c, err := SelfSigned("n1", now); return c.Certificate, err },
	}
	for name, issue := range issuers {
		t.Run(name, func(t *testing.T) {
			pemCert, err := issue()
			if err != nil {
				t.Fatal(err)
			}
			cert, err := ParseCertificate([]byte(pemCert))
			if err != nil {
				t.Fatal(err)
			}
			if want := now.Add(-time.Hour); !cert.NotBefore.Equal(want) {
				t.Errorf("NotBefore = %v, want %v", cert.NotBefore.UTC(), want)
			}
			if got := IssuedAt(cert); !got.Equal(now) {
				t.Errorf("IssuedAt = %v, want %v", got.UTC(), now)
			}
		})
	}
}

// TestIssuedAtUnderAYoungerCA checks the one exception to the backdating: a signer whose clock
// lags the CA's maker starts the certificate with its CA, and IssuedAt is the CA's signing time.
func TestIssuedAtUnderAYoungerCA(t *testing.T) {
	ca := newTestCA(t)
	caCert, _, _ := ca.Parse()
	leaf, err := IssueLeaf(ca, Leaf{CommonName: "early", Client: true}, now.Add(-30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	cert, _, _ := leaf.Parse()
	if !cert.NotBefore.Equal(caCert.NotBefore) {
		t.Errorf("NotBefore = %v, want the CA's %v", cert.NotBefore, caCert.NotBefore)
	}
	if got := IssuedAt(cert); !got.Equal(now) {
		t.Errorf("IssuedAt = %v, want the CA's signing time %v", got, now)
	}
}

func TestNewNodeIssuerNamesItsCluster(t *testing.T) {
	clusterCA, err := NewClusterCA("lab", now)
	if err != nil {
		t.Fatal(err)
	}
	december := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	nodeIssuer, err := NewNodeIssuer(clusterCA, "lab", december)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, err := nodeIssuer.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if got := cert.Subject.CommonName; got != "chalkos node issuer lab 2026-12" {
		t.Errorf("subject = %q", got)
	}
	if !IsNodeIssuer(cert) {
		t.Error("not a node issuer")
	}
	if got := NodeIssuerCluster(cert); got != "lab" {
		t.Errorf("NodeIssuerCluster = %q, want lab", got)
	}
	root, _ := ParseCertificate([]byte(clusterCA.Certificate))
	if got := NodeIssuerCluster(root); got != "" {
		t.Errorf("NodeIssuerCluster of the cluster CA = %q", got)
	}
	for _, bad := range []string{"", "two words"} {
		if _, err := NewNodeIssuer(clusterCA, bad, now); err == nil {
			t.Errorf("NewNodeIssuer for cluster %q succeeded", bad)
		}
	}
}

func TestResignNodeIssuer(t *testing.T) {
	_, nodeIssuer := newTestNodeIssuer(t)
	newOS, err := NewClusterCA("lab", now)
	if err != nil {
		t.Fatal(err)
	}
	node, err := IssueNode(nodeIssuer, NodeNames{CommonName: "n1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	resigned, err := ResignNodeIssuer(newOS, nodeIssuer, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	oldCert, _, _ := nodeIssuer.Parse()
	newCert, _, err := resigned.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if newCert.Subject.String() != oldCert.Subject.String() || !newCert.PublicKey.(*ecdsa.PublicKey).Equal(oldCert.PublicKey) {
		t.Errorf("re-signed node issuer %s does not keep the subject and key of %s", newCert.Subject, oldCert.Subject)
	}
	newRoot, _ := ParseCertificate([]byte(newOS.Certificate))
	if newCert.Issuer.String() != newRoot.Subject.String() || newCert.CheckSignatureFrom(newRoot) != nil {
		t.Error("the re-signed node issuer is not signed by the new cluster CA")
	}
	if err := ValidateNodeIssuer(resigned, newOS.Certificate); err != nil {
		t.Errorf("ValidateNodeIssuer: %v", err)
	}
	if _, err := verifyChain(t, newOS, node, []CertKey{resigned}, x509.ExtKeyUsageServerAuth); err != nil {
		t.Errorf("a node certificate of the old node issuer does not verify under the re-signed one: %v", err)
	}
}
