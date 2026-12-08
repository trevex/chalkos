package labtest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// ReadSecrets reads the secrets file CHALKLAB_SECRETS, plain JSON as test secrets are.
func ReadSecrets() (clustersecrets.Secrets, error) {
	data, err := os.ReadFile(os.Getenv("CHALKLAB_SECRETS"))
	if err != nil {
		return clustersecrets.Secrets{}, err
	}
	return clustersecrets.Read(data, nil)
}

// ClientCertificate issues a client certificate of the role from the cluster CA of CHALKLAB_SECRETS,
// valid for an hour, and fails the test when it cannot.
func ClientCertificate(t testing.TB, role pki.Role) *tls.Certificate {
	t.Helper()
	cert, err := IssueClientCertificate(role)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

// IssueClientCertificate is ClientCertificate for other goroutines than the test's.
func IssueClientCertificate(role pki.Role) (*tls.Certificate, error) {
	s, err := ReadSecrets()
	if err != nil {
		return nil, err
	}
	ck, err := pki.IssueClient(s.CA.Current.CertKey(), string(role), role, time.Hour, time.Now())
	if err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair([]byte(ck.Certificate), []byte(ck.Key))
	if err != nil {
		return nil, err
	}
	return &pair, nil
}

// DialNode connects to the installed node called name as a client with the certificate,
// verifying the node by the cluster CA of CHALKLAB_SECRETS and its name, and fails the test when it
// cannot.
func DialNode(t testing.TB, n *Node, name string, cert *tls.Certificate) *client.Conn {
	t.Helper()
	c, err := DialInstalled(n, name, cert)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// DialInstalled is DialNode for other goroutines than the test's.
func DialInstalled(n *Node, name string, cert *tls.Certificate) (*client.Conn, error) {
	s, err := ReadSecrets()
	if err != nil {
		return nil, err
	}
	ca, err := pki.ParseCertificate([]byte(s.CA.Current.Certificate))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return client.Dial(n.Addr, client.Options{Verify: client.ByCA(pool, name), Certificate: cert})
}

// ChalkdInfo polls the node's chalkd, without verifying its certificate, until it answers Info,
// as a node in maintenance mode does once it booted, for at most timeout, and returns the answer.
func ChalkdInfo(n *Node, timeout time.Duration) (*nodev1.InfoResponse, error) {
	cert, err := IssueClientCertificate(pki.RoleAdmin)
	if err != nil {
		return nil, err
	}
	c, err := client.Dial(n.Addr, client.Options{Verify: client.AnyCertificate(), Certificate: cert})
	if err != nil {
		return nil, err
	}
	var info *nodev1.InfoResponse
	err = Poll(timeout, 2*time.Second, func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		resp, err := c.Info(ctx, &nodev1.InfoRequest{})
		if err != nil {
			return err
		}
		info = resp
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("chalkd at %s did not answer: %w", n.Addr, err)
	}
	return info, nil
}

// WaitForNode waits until the installed node called name answers with its node certificate, and
// fails the test when it does not within two minutes.
func WaitForNode(t testing.TB, n *Node, name string) {
	t.Helper()
	if err := InstalledNodeAnswers(n, name); err != nil {
		t.Fatal(err)
	}
}

// InstalledNodeAnswers is WaitForNode for other goroutines than the test's.
func InstalledNodeAnswers(n *Node, name string) error {
	cert, err := IssueClientCertificate(pki.RoleAdmin)
	if err != nil {
		return err
	}
	c, err := DialInstalled(n, name, cert)
	if err != nil {
		return err
	}
	if err := Poll(2*time.Minute, 2*time.Second, func() error { return Info(c) }); err != nil {
		return fmt.Errorf("the installed node %s did not answer: %w", name, err)
	}
	return nil
}

// Info asks the node of the connection for Info, for at most 30 seconds.
func Info(c *client.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := c.Info(ctx, &nodev1.InfoRequest{})
	return err
}

// ChalkctlAt runs CHALKLAB_CHALKCTL as Chalkctl does, with the cluster files at file, unless it
// is empty, and the secrets file CHALKLAB_SECRETS, for the node n at its address, or for the
// cluster when n is nil.
func ChalkctlAt(t testing.TB, n *Node, file string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return ChalkctlAtContext(ctx, t, n, file, args...)
}

// ChalkctlAtContext is ChalkctlAt ended when ctx is.
func ChalkctlAtContext(ctx context.Context, t testing.TB, n *Node, file string, args ...string) (string, error) {
	t.Helper()
	if file != "" {
		args = append(args, "--file", file)
	}
	args = append(args, "--secrets", os.Getenv("CHALKLAB_SECRETS"))
	if n != nil {
		args = append(args, "--address", n.Addr)
	}
	return RunLogged(t, exec.CommandContext(ctx, os.Getenv("CHALKLAB_CHALKCTL"), args...))
}
