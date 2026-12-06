package e2e

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/lab"
	"github.com/chalkos-dev/chalkos/pkg/lab/labtest"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// chalkdEnv is what tests that talk to chalkd need besides the firmware and an image.
var chalkdEnv = []string{"CHALKLAB_CHALKCTL", "CHALKLAB_SECRETS", "CHALKLAB_FIXTURES"}

// node is a VM whose chalkd is reachable from the host.
type node = labtest.Node

// startNode boots a VM with a user-mode NIC that forwards a host port to chalkd, besides the
// forwards the configuration has.
func startNode(t testing.TB, c lab.VMConfig) *node {
	t.Helper()
	port, err := lab.FreePort()
	if err != nil {
		t.Fatal(err)
	}
	c.Forwards = append([]lab.Forward{{Host: port, Guest: 50000}}, c.Forwards...)
	return &node{VM: bootVM(t, c), Addr: fmt.Sprintf("127.0.0.1:%d", port)}
}

func readSecrets() (clustersecrets.Secrets, error) {
	data, err := os.ReadFile(os.Getenv("CHALKLAB_SECRETS"))
	if err != nil {
		return clustersecrets.Secrets{}, err
	}
	return clustersecrets.Read(data, nil)
}

// clientCertificate issues a client certificate of the role from the test OS CA.
func clientCertificate(t *testing.T, role pki.Role) *tls.Certificate {
	t.Helper()
	cert, err := issueClientCertificate(role)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func issueClientCertificate(role pki.Role) (*tls.Certificate, error) {
	s, err := readSecrets()
	if err != nil {
		return nil, err
	}
	ck, err := pki.IssueClient(s.OSCA, string(role), role, time.Hour, time.Now())
	if err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair([]byte(ck.Certificate), []byte(ck.Key))
	if err != nil {
		return nil, err
	}
	return &pair, nil
}

// waitForChalkd polls chalkd until it answers Info, as a node in maintenance mode does once it
// booted, and returns the answer.
func waitForChalkd(t *testing.T, n *node, timeout time.Duration) *nodev1.InfoResponse {
	t.Helper()
	info, err := chalkdInfo(n, timeout)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func chalkdInfo(n *node, timeout time.Duration) (*nodev1.InfoResponse, error) {
	cert, err := issueClientCertificate(pki.RoleAdmin)
	if err != nil {
		return nil, err
	}
	c, err := client.Dial(n.Addr, client.Options{Verify: client.AnyCertificate(), Certificate: cert})
	if err != nil {
		return nil, err
	}
	var info *nodev1.InfoResponse
	err = poll(timeout, 2*time.Second, func() error {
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

// chalkctl runs the chalkctl binary for the node, or for the cluster when n is nil, against the
// test cluster, with the named fleet documents of the fixtures, or none for "", as chalkctl client
// new takes none.
func chalkctl(t *testing.T, n *node, fleetName string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return chalkctlContext(ctx, t, n, fleetName, args...)
}

// chalkctlContext is chalkctl ended when ctx is.
func chalkctlContext(ctx context.Context, t *testing.T, n *node, fleetName string, args ...string) (string, error) {
	t.Helper()
	if fleetName != "" {
		args = append(args, "--fleet", fleetPath(fleetName))
	}
	args = append(args, "--secrets", os.Getenv("CHALKLAB_SECRETS"))
	if n != nil {
		args = append(args, "--address", n.Addr)
	}
	return runLogged(t, exec.CommandContext(ctx, os.Getenv("CHALKLAB_CHALKCTL"), args...))
}

// chalkctlWith runs chalkctl for the node, or for the cluster when n is nil, with a client file
// instead of the secrets file, which chalkctl refuses beside it.
func chalkctlWith(t *testing.T, n *node, fleetName, config string, args ...string) (string, error) {
	t.Helper()
	args = append(args, "--fleet", fleetPath(fleetName), "--config", config)
	if n != nil {
		args = append(args, "--address", n.Addr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("CHALKLAB_CHALKCTL"), args...)
	// No secrets file is at hand.
	cmd.Dir = t.TempDir()
	return runLogged(t, cmd)
}

// installInPlace waits for the node's maintenance boot and installs it in place.
func installInPlace(t *testing.T, n *node, name string) {
	t.Helper()
	if err := install(t, n, name); err != nil {
		t.Fatal(err)
	}
}

// install is installInPlace for other goroutines than the test's: it only logs to t.
func install(t *testing.T, n *node, name string) error {
	return installFrom(t, n, name, "base")
}

// installFrom installs the node as the named fleet documents of the fixtures defines it.
func installFrom(t *testing.T, n *node, name, fleetName string) error {
	info, err := chalkdInfo(n, 5*time.Minute)
	if err != nil {
		return err
	}
	if info.Mode != nodev1.Mode_MODE_MAINTENANCE {
		return fmt.Errorf("node %s is in mode %v, want maintenance", name, info.Mode)
	}
	if _, err := chalkctl(t, n, fleetName, "install", name, "--insecure"); err != nil {
		return fmt.Errorf("install %s: %w", name, err)
	}
	return nil
}

var fingerprintRE = regexp.MustCompile(`certificate fingerprint ([0-9a-f]{64})`)

// dialNode connects to an installed node as a client with the certificate, verifying the node
// by the test OS CA and its name.
func dialNode(t *testing.T, n *node, name string, cert *tls.Certificate) *client.Conn {
	t.Helper()
	c, err := dialInstalled(n, name, cert)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func dialInstalled(n *node, name string, cert *tls.Certificate) (*client.Conn, error) {
	s, err := readSecrets()
	if err != nil {
		return nil, err
	}
	ca, err := pki.ParseCertificate([]byte(s.OSCA.Certificate))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return client.Dial(n.Addr, client.Options{Verify: client.ByCA(pool, name), Certificate: cert})
}

func info(c *client.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := c.Info(ctx, &nodev1.InfoRequest{})
	return err
}

// refusesAnonymous reports nil once chalkd refuses a client without a certificate with TLS's
// certificate required alert. In TLS 1.3 the client's handshake ends before chalkd checks for a
// certificate, so a call sees the alert only as a broken connection at times; this reads it on a
// connection of its own. Any other answer is tried again until the timeout, and then returned.
func refusesAnonymous(n *node, timeout time.Duration) error {
	return poll(timeout, 2*time.Second, func() error {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", n.Addr, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13})
		if err != nil {
			return err
		}
		defer conn.Close()
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		if _, err = conn.Read(make([]byte, 1)); err == nil || !strings.Contains(err.Error(), "remote error: tls: certificate required") {
			return fmt.Errorf("chalkd at %s did not refuse a client without a certificate: %v", n.Addr, err)
		}
		return nil
	})
}

// waitForNode waits until the installed node serves its node certificate.
func waitForNode(t *testing.T, n *node, name string) {
	t.Helper()
	if err := installedNodeAnswers(n, name); err != nil {
		t.Fatal(err)
	}
}

func installedNodeAnswers(n *node, name string) error {
	cert, err := issueClientCertificate(pki.RoleAdmin)
	if err != nil {
		return err
	}
	c, err := dialInstalled(n, name, cert)
	if err != nil {
		return err
	}
	if err := poll(2*time.Minute, 2*time.Second, func() error { return info(c) }); err != nil {
		return fmt.Errorf("the installed node %s did not answer: %w", name, err)
	}
	return nil
}
