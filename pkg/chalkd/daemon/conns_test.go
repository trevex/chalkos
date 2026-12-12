package daemon

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/installstate"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// listen serves hs with TLS on a local port and returns the address.
func listen(t *testing.T, hs *http.Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go hs.ServeTLS(ln, "", "")
	t.Cleanup(func() { hs.Close() })
	return ln.Addr().String()
}

// pairOf is the certificate and key as TLS presents them.
func pairOf(t *testing.T, ck pki.CertKey) *tls.Certificate {
	t.Helper()
	pair, err := tls.X509KeyPair([]byte(ck.Certificate), []byte(ck.Key))
	if err != nil {
		t.Fatal(err)
	}
	return &pair
}

// TestConnsCloseRefusedPeers checks that closeRefused ends the streams of the peers the check
// refuses, each on its own connection, and leaves the others open.
func TestConnsCloseRefusedPeers(t *testing.T) {
	now := time.Now()
	clusterCA, err := pki.NewClusterCA("lab", now)
	if err != nil {
		t.Fatal(err)
	}
	nodeIssuer, err := pki.NewNodeIssuer(clusterCA, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	served, err := pki.SelfSigned("chalkd", now)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pki.BundlePool(clusterCA.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	// Each request streams until its client goes away.
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	open := &conns{}
	hs := httpServer(h, chalkd.TLSConfig(chalkd.StaticCertificate(pairOf(t, served)), chalkd.StaticCAs(pool)))
	hs.ConnState = open.state
	addr := listen(t, hs)
	stream := func(name string) io.ReadCloser {
		t.Helper()
		node, err := pki.IssueNode(nodeIssuer, pki.NodeNames{CommonName: name}, now)
		if err != nil {
			t.Fatal(err)
		}
		// A transport of its own makes a connection of its own.
		tr := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true, Certificates: []tls.Certificate{*pairOf(t, node)}}}
		t.Cleanup(tr.CloseIdleConnections)
		resp, err := (&http.Client{Transport: tr}).Get("https://" + addr + "/")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp.Body
	}
	cp2a, cp2b, cp1 := stream("cp2"), stream("cp2"), stream("cp1")
	refuse := func(name string) func(*x509.Certificate) error {
		return func(cert *x509.Certificate) error {
			if cert.Subject.CommonName == name {
				return errors.New("revoked")
			}
			return nil
		}
	}
	if got := open.closeRefused(refuse("cp2")); !slices.Equal(got, []string{"cp2 (2 connections)"}) {
		t.Errorf("closed %v, want cp2's two connections", got)
	}
	for _, body := range []io.ReadCloser{cp2a, cp2b} {
		if _, err := io.ReadAll(body); err == nil {
			t.Error("a stream of cp2 ended without an error")
		}
	}
	// cp1's connection was still open: it is closed now, and only now.
	if got := open.closeRefused(refuse("cp1")); !slices.Equal(got, []string{"cp1 (1 connection)"}) {
		t.Errorf("closed %v, want cp1's connection", got)
	}
	if _, err := io.ReadAll(cp1); err == nil {
		t.Error("cp1's stream ended without an error")
	}
}

// TestUpdateTrustClosesRevokedConnections checks that the Logs streams a client opened end once an
// UpdateTrust revoking it commits, and that chalkd says so.
func TestUpdateTrustClosesRevokedConnections(t *testing.T) {
	now := time.Now()
	clusterCA, err := pki.NewClusterCA("lab", now)
	if err != nil {
		t.Fatal(err)
	}
	nodeIssuer, err := pki.NewNodeIssuer(clusterCA, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	node, err := pki.IssueNode(nodeIssuer, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	paths := chalkd.PathsUnder(t.TempDir())
	dir := filepath.Join(paths.StateDir, "chalkd")
	trust := &nodev1.TrustBundle{ClusterCa: []byte(clusterCA.Certificate), Cluster: "lab", NodeIssuer: []byte(nodeIssuer.Certificate)}
	file, err := installstate.TrustJSON(trust)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, installstate.NodeCertificateFile), node.Certificate+node.Key)
	writeFile(t, filepath.Join(dir, installstate.CAFile), clusterCA.Certificate)
	writeFile(t, filepath.Join(dir, installstate.TrustFile), string(file))
	n, err := chalkd.LoadNodeCertificate(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The journal gives a line, then follows until the call ends.
	journal := func(ctx context.Context, _ *nodev1.LogsRequest) (io.ReadCloser, error) {
		r, w := io.Pipe()
		go func() {
			w.Write([]byte("started\n"))
			<-ctx.Done()
			w.CloseWithError(ctx.Err())
		}()
		return r, nil
	}
	srv := &chalkd.Server{Mode: nodev1.Mode_MODE_NORMAL, Certificate: n, Paths: paths, Journal: journal}
	addr := listen(t, apiServer(srv, chalkd.TLSConfig(n.GetCertificate, n.ClientCAs)))
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	dialAs := func(name string, role pki.Role) *client.Conn {
		t.Helper()
		ck, err := pki.IssueClient(clusterCA, name, role, time.Hour, now)
		if err != nil {
			t.Fatal(err)
		}
		c, err := client.Dial(addr, client.Options{Verify: client.AnyCertificate(), Certificate: pairOf(t, ck)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		return c
	}
	var streams []interface {
		Receive() (*nodev1.LogsResponse, error)
	}
	for range 2 {
		s, err := dialAs("cp2", pki.RoleReader).Logs(context.Background(), &nodev1.LogsRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Receive(); err != nil {
			t.Fatalf("cp2's stream: %v", err)
		}
		streams = append(streams, s)
	}
	sign := func(version uint64, list any) *nodev1.SignedList {
		data, _ := json.Marshal(list)
		sig, err := pki.SignList(clusterCA, data)
		if err != nil {
			t.Fatal(err)
		}
		return &nodev1.SignedList{Version: version, List: data, Signature: sig}
	}
	trust.Generation = 2
	trust.Revocations = sign(13, clustersecrets.Revocations{Version: 13, Entries: []clustersecrets.Revocation{{Name: "cp2", IssuedBefore: now.Add(time.Minute)}}})
	trust.Retired = sign(1, clustersecrets.Retired{Version: 1})
	resp, err := dialAs("chalkctl", pki.RoleAdmin).UpdateTrust(context.Background(), &nodev1.UpdateTrustRequest{Trust: trust})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resp.Closed, []string{"cp2 (2 connections)"}) {
		t.Errorf("closed %v, want cp2's two connections", resp.Closed)
	}
	for _, s := range streams {
		if _, err := s.Receive(); err == nil {
			t.Error("cp2's stream goes on")
		}
	}
	if want := "closed 2 connections authenticated as cp2: issued "; !strings.Contains(logged.String(), want) || !strings.Contains(logged.String(), "(revocations v13)") {
		t.Errorf("the log %q lacks %q", logged.String(), want)
	}
}
