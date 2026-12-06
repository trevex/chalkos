package chalkd

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	kubernetesplugin "github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/chalkd/renewal/renewaltest"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/hook"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/testwait"
)

// controlPlaneOf is a control-plane node whose share holds the node CA of c.
func controlPlaneOf(t *testing.T, c creds, adjust ...func(*kubernetesplugin.Options)) *Server {
	t.Helper()
	s, _ := kubernetesServer(t, k8s.KindControlPlane, true, adjust...)
	k := secretstest.KubernetesSecrets(t, time.Now())
	kubernetestest.WriteMaterials(t, kubernetesState(s).Paths, secretstest.KubernetesMaterials(t, *k, c.nodeCA, k8s.KindControlPlane, "n1", time.Now()))
	return s
}

// issueHook calls issue-node-certificate with the request on the chalkd at addr as the client of
// cert.
func issueHook(t *testing.T, addr string, cert *tls.Certificate, request []byte) (*hookv1.RunResponse, error) {
	t.Helper()
	args, err := structpb.NewStruct(map[string]any{"certificateRequest": base64.StdEncoding.EncodeToString(request)})
	if err != nil {
		t.Fatal(err)
	}
	return hookv1connect.NewHookServiceClient(dial(t, addr, cert).RPC()).Run(context.Background(),
		&hookv1.RunRequest{Hook: kubernetesplugin.IssueNodeCertificateHook, Args: args})
}

// denial is a hook's DENIED answer as "domain/REASON: message"; its result when it did not deny.
func denial(resp *hookv1.RunResponse) string {
	if resp.Result != hookv1.RunResponse_RESULT_DENIED {
		return resp.Result.String()
	}
	return resp.Reason.Domain + "/" + resp.Reason.Reason + ": " + resp.Message
}

// certificateRequest returns a PKCS #10 request for a new key, with the names given, and the key.
func certificateRequest(t *testing.T, commonName string, dnsNames ...string) ([]byte, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: commonName}, DNSNames: dnsNames}, key)
	if err != nil {
		t.Fatal(err)
	}
	return der, key
}

func pair(t *testing.T, ck pki.CertKey) *tls.Certificate {
	t.Helper()
	p, err := tls.X509KeyPair([]byte(ck.Certificate), []byte(ck.Key))
	if err != nil {
		t.Fatal(err)
	}
	return &p
}

// TestIssueNodeCertificateHook checks that a control plane issues the calling node a certificate
// for exactly the names of the one it called with, and that the hook takes nodes alone, of its own
// cluster, and requests for a P-256 key signed with it.
func TestIssueNodeCertificateHook(t *testing.T) {
	c := newCreds(t)
	addr := serve(t, controlPlaneOf(t, c), c, c.pool)
	names := pki.NodeNames{CommonName: "w1", DNSNames: []string{"w1", "w1.lan"}, IPs: []net.IP{net.ParseIP("10.0.0.21")}}
	w1, err := pki.IssueNode(c.nodeCA, names, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// The request asks for other names; the certificate carries the caller's.
	request, key := certificateRequest(t, "cp1", "cp1", "kubernetes")
	resp, err := issueHook(t, addr, pair(t, w1), request)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Result != hookv1.RunResponse_RESULT_OK {
		t.Fatalf("the hook answered %s", denial(resp))
	}
	keyPEM, _ := pki.EncodeKey(key)
	renewed, err := pki.VerifyNode(resp.Facts.Fields["certificateChain"].GetStringValue(), keyPEM, c.ca.Certificate, time.Now())
	if err != nil {
		t.Fatalf("the renewed certificate: %v", err)
	}
	if got := pki.NamesOf(renewed.Leaf); !got.Equal(names) {
		t.Errorf("renewed for %+v, want exactly %+v", got, names)
	}
	if nodeCA, _ := pki.ParseCertificate([]byte(c.nodeCA.Certificate)); renewed.Leaf.CheckSignatureFrom(nodeCA) != nil {
		t.Error("the renewed certificate is not of lab's node CA")
	}

	// A node of another cluster is refused before any hook runs.
	dbA, err := pki.NewNodeCA(c.ca, "db-a", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cp9, err := pki.IssueNode(dbA, pki.NodeNames{CommonName: "cp9", DNSNames: []string{"cp9"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := issueHook(t, addr, pair(t, cp9), request); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("a node of another cluster: %v, want unauthenticated", err)
	}
	for name, tc := range map[string]struct {
		cert *tls.Certificate
		code connect.Code
		want string
	}{
		"an admin":       {c.clients[pki.RoleAdmin], connect.CodePermissionDenied, "hook issue-node-certificate needs the node role"},
		"a reader":       {c.clients[pki.RoleReader], connect.CodePermissionDenied, "hook issue-node-certificate needs the node role"},
		"no certificate": {nil, connect.CodeUnavailable, ""},
	} {
		if _, err := issueHook(t, addr, tc.cert, request); connect.CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %v %q", name, err, tc.code, tc.want)
		}
	}

	broken := append([]byte{}, request...)
	broken[len(broken)-1] ^= 0xff
	// Node keys are P-256; a request for any other key is refused.
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, edKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var notP256 [][]byte
	for _, k := range []crypto.Signer{p384, edKey} {
		der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "w1"}}, k)
		if err != nil {
			t.Fatal(err)
		}
		notP256 = append(notP256, der)
	}
	for name, request := range map[string][]byte{
		"a request of another key":     broken,
		"a request that is no PKCS":    []byte("not a request"),
		"a request for a P-384 key":    notP256[0],
		"a request for an Ed25519 key": notP256[1],
	} {
		resp, err := issueHook(t, addr, pair(t, w1), request)
		if err != nil || !strings.HasPrefix(denial(resp), "kubernetes.chalkos.dev/BAD_CERTIFICATE_REQUEST: ") {
			t.Errorf("%s: %v %v, want a denial", name, resp, err)
		}
	}
}

// TestIssueNodeCertificateOnControlPlanesOnly checks that a worker, and a control plane that left
// etcd, deny the hook, and that an image without the Kubernetes flavor has no such hook.
func TestIssueNodeCertificateOnControlPlanesOnly(t *testing.T) {
	c := newCreds(t)
	worker, _ := kubernetesServer(t, k8s.KindWorker, true)
	left := controlPlaneOf(t, c)
	if err := kubernetesState(left).MarkLeft(time.Now()); err != nil {
		t.Fatal(err)
	}
	request, _ := certificateRequest(t, "n2")
	for name, tc := range map[string]struct {
		s    *Server
		want string
	}{
		"a worker":                       {worker, "kubernetes.chalkos.dev/NOT_A_CONTROL_PLANE: the node is not a control plane; control-plane nodes renew node certificates"},
		"a control plane that left etcd": {left, "kubernetes.chalkos.dev/NOT_A_CONTROL_PLANE: the node left etcd and signs no node certificates"},
	} {
		resp, err := issueHook(t, serve(t, tc.s, c, c.pool), c.clients[pki.RoleNode], request)
		if err != nil || !strings.HasPrefix(denial(resp), tc.want) {
			t.Errorf("%s: %v %v, want %q", name, resp, err, tc.want)
		}
	}
	plain, _ := installedServer(t, section("", ""), false)
	_, err := issueHook(t, serve(t, plain, c, c.pool), c.clients[pki.RoleNode], request)
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "the image declares no hooks") {
		t.Errorf("a node without Kubernetes: %v", err)
	}
}

// withRetiredAndCutoff has the node of s trust lists of c that retire w7 and cut cp2 and n1 off at
// cutoff.
func withRetiredAndCutoff(t *testing.T, s *Server, c creds, cutoff time.Time) {
	t.Helper()
	b := withLists(c.trust(), 2,
		revocationsOf(t, c.ca, 13, clustersecrets.Revocation{Name: "cp2", IssuedBefore: cutoff}, clustersecrets.Revocation{Name: "n1", IssuedBefore: cutoff}),
		retiredOf(t, c.ca, 4, "w7"))
	if err := s.Certificate.ReplaceTrust(b); err != nil {
		t.Fatal(err)
	}
}

// runIssueHook runs the control plane's issue-node-certificate for a caller of the names, as chalkd
// does for a call it admitted.
func runIssueHook(t *testing.T, s *Server, c creds, name string) *hookv1.RunResponse {
	t.Helper()
	ck, err := pki.IssueNode(c.nodeCA, pki.NodeNames{CommonName: name, DNSNames: []string{name}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	peer, _ := pki.ParseCertificate([]byte(ck.Certificate))
	request, _ := certificateRequest(t, name)
	args, _ := structpb.NewStruct(map[string]any{"certificateRequest": base64.StdEncoding.EncodeToString(request)})
	for _, h := range kubernetesOf(s).Hooks() {
		if h.Name() == kubernetesplugin.IssueNodeCertificateHook {
			resp, err := h.Run(context.Background(), hook.Call{Hook: h.Name(), Peer: peer}, args)
			if err != nil {
				t.Fatal(err)
			}
			return resp
		}
	}
	t.Fatal("the Kubernetes flavor has no hook issue-node-certificate")
	return nil
}

// TestRenewRefusesARetiredName checks that a control plane issues no certificate for a name its
// trust retires; chalkd refuses such a peer before any hook runs, too.
func TestRenewRefusesARetiredName(t *testing.T) {
	c := newCreds(t)
	s := controlPlaneOf(t, c)
	addr := serve(t, s, c, c.pool)
	withRetiredAndCutoff(t, s, c, time.Now().Add(-time.Hour))
	want := "kubernetes.chalkos.dev/NOT_ISSUABLE: w7 is retired (retired v4); a replacement node needs a new name"
	if got := denial(runIssueHook(t, s, c, "w7")); got != want {
		t.Errorf("w7: %s, want %s", got, want)
	}
	if resp := runIssueHook(t, s, c, "w1"); resp.Result != hookv1.RunResponse_RESULT_OK {
		t.Errorf("w1: %s", denial(resp))
	}
	request, _ := certificateRequest(t, "w7")
	if _, err := issueHook(t, addr, nodePair(t, c.nodeCA, "w7", time.Now()), request); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("w7 over the network: %v, want unauthenticated", err)
	}
}

// TestRenewRefusesAFutureCutoff checks that a control plane issues no certificate for a name whose
// cutoff lies ahead, for another node and for itself: one issued now would be refused at once.
func TestRenewRefusesAFutureCutoff(t *testing.T) {
	c := newCreds(t)
	s := controlPlaneOf(t, c)
	issued, err := pki.IssueNode(c.nodeCA, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now().Add(-30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	s.Certificate = loadedCertificate(t, c, issued)
	cutoff := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	withRetiredAndCutoff(t, s, c, cutoff)
	want := "kubernetes.chalkos.dev/NOT_ISSUABLE: cp2's cutoff " + cutoff.Format(time.RFC3339) + " lies ahead; it is renewed after it"
	if got := denial(runIssueHook(t, s, c, "cp2")); got != want {
		t.Errorf("cp2: %s, want %s", got, want)
	}
	r := NewNodeRenewal(s.Certificate, kubernetesOf(s).IssueNodeCertificate)
	before := s.Certificate.Fingerprint()
	// Its own certificate, issued before the cutoff, is revoked: it renews itself not even after.
	want = "n1's certificate is revoked: issued "
	if err := r.Renew(context.Background(), time.Now()); codeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), want) {
		t.Errorf("the control plane's own renewal: %v, want %q", err, want)
	}
	if s.Certificate.Fingerprint() != before {
		t.Error("the refused renewal replaced the certificate")
	}
}

// TestRenewRefusesARevokedControlPlane checks that a control plane whose own certificate its trust
// cuts off issues itself no new one: the cutoff lies behind, so the name is issuable to a node
// that holds a later certificate, but the certificate the request comes with is revoked.
func TestRenewRefusesARevokedControlPlane(t *testing.T) {
	c := newCreds(t)
	s := controlPlaneOf(t, c)
	// Issued under a node CA made just now, the certificate's issue time is the CA's.
	issued, err := pki.IssueNode(c.nodeCA, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s.Certificate = loadedCertificate(t, c, issued)
	withRetiredAndCutoff(t, s, c, time.Now())
	r := NewNodeRenewal(s.Certificate, kubernetesOf(s).IssueNodeCertificate)
	before := s.Certificate.Fingerprint()
	if err := r.Renew(context.Background(), time.Now()); codeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), "n1's certificate is revoked: issued ") {
		t.Errorf("the revoked control plane's own renewal: %v", err)
	}
	if s.Certificate.Fingerprint() != before {
		t.Error("the refused renewal replaced the certificate")
	}
}

// loadedCertificate is the node certificate store of a node with the certificate.
func loadedCertificate(t *testing.T, c creds, cert pki.CertKey) *NodeCertificate {
	t.Helper()
	c.node = cert
	n, err := LoadNodeCertificate(nodeCertificateDir(t, c))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestWorkerRenewsThroughControlPlane(t *testing.T) {
	c := newCreds(t)
	addr := serve(t, controlPlaneOf(t, c), c, c.pool)
	names := pki.NodeNames{CommonName: "w1", DNSNames: []string{"w1"}, IPs: []net.IP{net.ParseIP("10.0.0.21")}}
	// Issued a while ago, so the renewed certificate ends later.
	issued, err := pki.IssueNode(c.nodeCA, names, time.Now().Add(-30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	w1 := loadedCertificate(t, c, issued)
	before := w1.Fingerprint()
	r := NewNodeRenewal(w1, func(ctx context.Context, request []byte) (string, error) {
		return kubernetesplugin.RenewThrough(ctx, w1, addr, request)
	})
	if err := r.Renew(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if w1.Fingerprint() == before || !pki.NamesOf(w1.Current().Leaf).Equal(names) {
		t.Errorf("serves %+v after the renewal", pki.NamesOf(w1.Current().Leaf))
	}

	// A peer that is no node, such as a chalkd in maintenance mode, is not asked.
	maintenanceNode, _ := newTestServer(t, maintenance, vda)
	maintenanceAddr := serve(t, maintenanceNode, c, nil)
	request, _ := certificateRequest(t, "w1")
	if _, err := kubernetesplugin.RenewThrough(context.Background(), w1, maintenanceAddr, request); err == nil {
		t.Error("asked a peer without a node certificate")
	}
}

// hookOnlyControlPlane serves HookService alone, as the node of c, and answers
// issue-node-certificate with a certificate for names, or with a denial when deny is set.
type hookOnlyControlPlane struct {
	nodeCA pki.CertKey
	names  pki.NodeNames
	deny   bool
}

func (h hookOnlyControlPlane) Run(_ context.Context, req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
	if req.Hook != kubernetesplugin.IssueNodeCertificateHook {
		return nil, connect.NewError(connect.CodeInvalidArgument, "no such hook")
	}
	if h.deny {
		return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_DENIED, Message: "w1 is retired (retired v4); a replacement node needs a new name",
			Reason: &nodev1.ReasonDetail{Domain: "kubernetes.chalkos.dev", Reason: "NOT_ISSUABLE"}}, nil
	}
	request, err := base64.StdEncoding.DecodeString(req.Args.Fields["certificateRequest"].GetStringValue())
	if err != nil {
		return nil, err
	}
	chain, err := signRequest(h.nodeCA, h.names, request, time.Now())
	if err != nil {
		return nil, err
	}
	facts, _ := structpb.NewStruct(map[string]any{"certificateChain": chain})
	return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_OK, Facts: facts}, nil
}

// TestWorkerRenewsThroughTheHook checks that a worker renews through a control plane that serves
// HookService alone, and fails the renewal with the control plane's denial.
func TestWorkerRenewsThroughTheHook(t *testing.T) {
	c := newCreds(t)
	names := pki.NodeNames{CommonName: "w1", DNSNames: []string{"w1"}}
	issued, err := pki.IssueNode(c.nodeCA, names, time.Now().Add(-30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	w1 := loadedCertificate(t, c, issued)
	for _, deny := range []bool{false, true} {
		server := connect.NewServer()
		hookv1connect.RegisterHookServiceHandler(server, hookOnlyControlPlane{nodeCA: c.nodeCA, names: names, deny: deny})
		mux := http.NewServeMux()
		connecthttp.Mount(mux, server)
		addr := serveTLS(t, mux, TLSConfig(StaticCertificate(pair(t, c.node)), StaticCAs(c.pool)))
		before := w1.Fingerprint()
		r := NewNodeRenewal(w1, func(ctx context.Context, request []byte) (string, error) {
			return kubernetesplugin.RenewThrough(ctx, w1, addr, request)
		})
		err := r.Renew(context.Background(), time.Now())
		switch {
		case !deny && (err != nil || w1.Fingerprint() == before):
			t.Errorf("renewal: %v, certificate replaced %v", err, w1.Fingerprint() != before)
		case deny && (err == nil || !strings.Contains(err.Error(), "did not issue a node certificate: kubernetes.chalkos.dev/NOT_ISSUABLE: w1 is retired")):
			t.Errorf("a denied renewal: %v", err)
		}
	}
}

func TestRenewalThresholdsAndBackoff(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c := newCreds(t)
		cert := loadedCertificate(t, c, c.node)
		leaf := cert.Current().Leaf
		failing := true
		issued := 0
		r := NewNodeRenewal(cert, func(_ context.Context, request []byte) (string, error) {
			issued++
			if failing {
				return "", errors.New("connection refused")
			}
			return signRequest(c.nodeCA, pki.NamesOf(leaf), request, time.Now())
		})
		// The renewal starts half an hour before two thirds of the lifetime passed.
		renewAt := pki.RenewAt(leaf)
		time.Sleep(time.Until(renewAt.Add(-30 * time.Minute)))
		start := time.Now()
		next := renewaltest.Run(t, r)
		first := next()
		if wait := first.Sub(start); wait >= time.Hour/10 {
			t.Errorf("the first check comes after %v, want soon after the start", wait)
		}
		// Before two thirds of the lifetime nothing is renewed, and the next check is about an hour on.
		if issued != 0 {
			t.Error("renewed before two thirds of the lifetime passed")
		}
		at := next()
		if wait := at.Sub(first); wait < 54*time.Minute || wait > 66*time.Minute {
			t.Errorf("the next check comes after %v, want about an hour", wait)
		}
		// Once due, failures are tried again after about a minute, doubling up to about an hour; each
		// wait is spread by up to a tenth either way, so nodes that failed together do not retry together.
		var retries []time.Duration
		for range 9 {
			prev := at
			at = next()
			retries = append(retries, at.Sub(prev))
		}
		want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour, time.Hour}
		for i := range want {
			if retries[i] < want[i]-want[i]/10 || retries[i] > want[i]+want[i]/10 {
				t.Fatalf("waits after failures %v, want about %v", retries, want)
			}
		}
		if slices.Equal(retries, want) {
			t.Errorf("waits after failures %v carry no jitter", retries)
		}
		problem := r.Problem()
		if !strings.HasPrefix(problem, "renewal failing: connection refused; expires ") || !strings.Contains(problem, leaf.NotAfter.UTC().Format(time.RFC3339)) {
			t.Errorf("problem = %q", problem)
		}
		if cert.Current().Leaf != leaf {
			t.Error("a failed renewal replaced the certificate")
		}
		failing = false
		renewed := next()
		if wait := next().Sub(renewed); wait < 54*time.Minute {
			t.Errorf("after the renewal the next check comes after %v", wait)
		}
		if r.Problem() != "" || cert.Current().Leaf.SerialNumber.Cmp(leaf.SerialNumber) == 0 {
			t.Errorf("after a renewal: problem %q, serial unchanged %v", r.Problem(), cert.Current().Leaf.SerialNumber.Cmp(leaf.SerialNumber) == 0)
		}
	})
}

func TestRenewalRefusesWhatItDidNotAskFor(t *testing.T) {
	c := newCreds(t)
	cert := loadedCertificate(t, c, c.node)
	leaf := cert.Current().Leaf
	other := newCreds(t)
	for name, issue := range map[string]func(request []byte) (string, error){
		"other names": func(request []byte) (string, error) {
			return signRequest(c.nodeCA, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1", "kubernetes"}}, request, time.Now())
		},
		"another key": func([]byte) (string, error) {
			ck, err := pki.IssueNode(c.nodeCA, pki.NamesOf(leaf), time.Now())
			return ck.Certificate, err
		},
		"another OS CA": func(request []byte) (string, error) {
			return signRequest(other.nodeCA, pki.NamesOf(leaf), request, time.Now())
		},
		"no later end": func(request []byte) (string, error) {
			return signRequest(c.nodeCA, pki.NamesOf(leaf), request, leaf.NotBefore.Add(time.Hour))
		},
		"garbage": func([]byte) (string, error) { return "garbage", nil },
	} {
		r := NewNodeRenewal(cert, func(_ context.Context, request []byte) (string, error) { return issue(request) })
		if err := r.Renew(context.Background(), time.Now()); err == nil {
			t.Errorf("%s: renewed", name)
		}
		if cert.Current().Leaf != leaf {
			t.Errorf("%s: replaced the certificate", name)
		}
	}
}

func TestIssueNodeCertificateLocallyOnControlPlanes(t *testing.T) {
	c := newCreds(t)
	s := controlPlaneOf(t, c)
	issued, err := pki.IssueNode(c.nodeCA, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now().Add(-30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	s.Certificate = loadedCertificate(t, c, issued)
	r := NewNodeRenewal(s.Certificate, kubernetesOf(s).IssueNodeCertificate)
	before := s.Certificate.Fingerprint()
	if err := r.Renew(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if s.Certificate.Fingerprint() == before {
		t.Error("the control plane did not renew its own certificate")
	}
}

// TestRenewOnApplyConfig checks the test images' hook: with it, ApplyConfig renews the node
// certificate though it is not due; without it, as on every other image, it does not.
func TestRenewOnApplyConfig(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		for _, hook := range []bool{false, true} {
			s, _ := installedServer(t, section("", ""), false)
			withNodeCertificate(t, s)
			s.RenewOnApplyConfig = hook
			issued := make(chan struct{}, 1)
			s.Renewal = NewNodeRenewal(s.Certificate, func(context.Context, []byte) (string, error) {
				issued <- struct{}{}
				return "", errors.New("the test issues none")
			})
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { s.Renewal.Run(ctx); close(done) }()
			// OS CAs alone, as a rotation delivers them, renew nothing.
			if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Trust: withOSCAs(s, s.Certificate.OSCA())}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			select {
			case <-issued:
				t.Error("delivering OS CAs alone renewed the node certificate")
			default:
			}
			recorded, _ := readIdentity(s)
			if _, err := deliver(context.Background(), s, string(recorded), &nodev1.ApplyConfigRequest{}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			select {
			case <-issued:
				if !hook {
					t.Error("ApplyConfig renewed the node certificate without the test hook")
				}
			default:
				if hook {
					t.Error("ApplyConfig did not renew the node certificate with the test hook")
				}
			}
			cancel()
			<-done
		}
	})
}

// silentPeer completes TLS handshakes as the node of cert and then never answers, until the
// client closes the connection.
func silentPeer(t *testing.T, cert pki.CertKey) string {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{*pair(t, cert)}, NextProtos: []string{"h2", "http/1.1"}, MinVersion: tls.VersionTLS13})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(io.Discard, conn)
			}()
		}
	}()
	return ln.Addr().String()
}

func TestRenewalAttemptsEndAtTheirDeadline(t *testing.T) {
	c := newCreds(t)
	addr := silentPeer(t, c.node)
	issued, err := pki.IssueNode(c.nodeCA, pki.NodeNames{CommonName: "w1", DNSNames: []string{"w1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w1 := loadedCertificate(t, c, issued)
	r := NewNodeRenewal(w1, func(ctx context.Context, request []byte) (string, error) {
		return kubernetesplugin.RenewThrough(ctx, w1, addr, request)
	})
	r.Timeout = time.Second
	// The certificate is new, so only the forced renewal makes an attempt.
	renew := r.Renew
	ended := make(chan error, 1)
	r.Renew = func(ctx context.Context, now time.Time) error {
		err := renew(ctx, now)
		ended <- err
		return err
	}

	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	r.Force()
	start := time.Now()
	select {
	case err := <-ended:
		if err == nil {
			t.Error("an attempt with a silent peer succeeded")
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("an attempt with a silent peer still runs after %v", time.Since(start))
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the attempt ended after %v, want about its deadline of %v", elapsed, r.Timeout)
	}
	testwait.Eventually(t, "the failed attempt to be the renewal's problem", func() bool {
		return strings.HasPrefix(r.Problem(), "renewal failing: ")
	})
	cancel()
	<-done

	// The attempt's connection and the goroutines serving it are gone.
	testwait.Eventually(t, fmt.Sprintf("%d goroutines at most, as before the attempt", before), func() bool { return runtime.NumGoroutine() <= before })
}

// On a control plane whose loop runs, the test images' hook renews the control plane's
// certificates after ApplyConfig too.
func TestRenewOnApplyConfigRenewsTheControlPlane(t *testing.T) {
	s, _ := kubernetesServer(t, k8s.KindControlPlane, true)
	if _, err := kubernetestest.Bootstrap(context.Background(), kubernetesOf(s)); err != nil {
		t.Fatal(err)
	}
	s.RenewOnApplyConfig = true
	apiServer := filepath.Join(kubernetesState(s).PKI, kpki.FileAPIServer)
	before, err := os.ReadFile(apiServer)
	if err != nil {
		t.Fatal(err)
	}
	recorded, _ := readIdentity(s)
	if _, err := deliver(context.Background(), s, string(recorded), &nodev1.ApplyConfigRequest{}); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "the control plane's certificates to be renewed", func() bool {
		after, _ := os.ReadFile(apiServer)
		return len(after) > 0 && string(after) != string(before)
	})
}

// A certificate delivered while a renewal runs, as by chalkctl node renew, stays: the renewal
// ends without replacing it and without failing.
func TestRenewalKeepsACertificateDeliveredMeanwhile(t *testing.T) {
	c := newCreds(t)
	names := pki.NodeNames{CommonName: "w1", DNSNames: []string{"w1"}}
	issued, err := pki.IssueNode(c.nodeCA, names, time.Now().Add(-30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	cert := loadedCertificate(t, c, issued)
	delivered, err := pki.IssueNode(c.nodeCA, names, time.Now().Add(-15*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	r := NewNodeRenewal(cert, func(_ context.Context, request []byte) (string, error) {
		if err := cert.Replace(delivered.Certificate, delivered.Key, time.Now()); err != nil {
			t.Fatal(err)
		}
		return signRequest(c.nodeCA, names, request, time.Now())
	})
	if err := r.Renew(context.Background(), time.Now()); err != nil {
		t.Errorf("the renewal failed: %v", err)
	}
	want, _ := pki.ParseCertificate([]byte(delivered.Certificate))
	if got := cert.Fingerprint(); got != pki.Fingerprint(want.Raw) {
		t.Error("the renewal replaced the certificate delivered while it ran")
	}
	reloaded, err := LoadNodeCertificate(filepath.Dir(cert.path))
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Fingerprint() != pki.Fingerprint(want.Raw) {
		t.Error("STATE holds another certificate than the one delivered")
	}
}

// signRequest issues a node certificate of nodeCA for the key of a PKCS #10 request, for the
// names given, as a control plane does.
func signRequest(nodeCA pki.CertKey, names pki.NodeNames, request []byte, now time.Time) (string, error) {
	csr, err := x509.ParseCertificateRequest(request)
	if err != nil {
		return "", err
	}
	return pki.SignNode(nodeCA, names, csr.PublicKey.(*ecdsa.PublicKey), now)
}

// A node renewal without an issuer issues nothing, also when forced, and keeps the certificate;
// once due it logs that once instead.
func TestNodeRenewalWithoutAnIssuer(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	testwait.Bubble(t, func(t *testing.T) {
		c := newCreds(t)
		cert := loadedCertificate(t, c, c.node)
		leaf := cert.Current().Leaf
		r := NewNodeRenewal(cert, nil)
		if r.Renew != nil {
			t.Fatal("a renewal without an issuer renews")
		}
		time.Sleep(time.Until(pki.RenewAt(leaf).Add(time.Minute)))
		next := renewaltest.Run(t, r)
		next()
		r.Force()
		next()
		if cert.Current().Leaf != leaf || r.Problem() != "" {
			t.Errorf("certificate replaced %v, problem %q", cert.Current().Leaf != leaf, r.Problem())
		}
		want := "node certificate is due for renewal and expires " + leaf.NotAfter.UTC().Format(time.RFC3339) + "; nothing on this node renews it"
		if n := strings.Count(logged.String(), want); n != 1 || strings.Contains(logged.String(), "renewed") {
			t.Errorf("logged %q, want %q once", logged.String(), want)
		}
	})
}
