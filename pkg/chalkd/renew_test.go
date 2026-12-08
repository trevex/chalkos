package chalkd

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkd/renewal/renewaltest"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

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
			return signRequest(c.nodeIssuer, pki.NamesOf(leaf), request, time.Now())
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
			return signRequest(c.nodeIssuer, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1", "other"}}, request, time.Now())
		},
		"another key": func([]byte) (string, error) {
			ck, err := pki.IssueNode(c.nodeIssuer, pki.NamesOf(leaf), time.Now())
			return ck.Certificate, err
		},
		"another cluster CA": func(request []byte) (string, error) {
			return signRequest(other.nodeIssuer, pki.NamesOf(leaf), request, time.Now())
		},
		"no later end": func(request []byte) (string, error) {
			return signRequest(c.nodeIssuer, pki.NamesOf(leaf), request, leaf.NotBefore.Add(time.Hour))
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
			// cluster CAs alone, as a rotation delivers them, renew nothing.
			if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Trust: withClusterCAs(s, s.Certificate.ClusterCA())}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			select {
			case <-issued:
				t.Error("delivering cluster CAs alone renewed the node certificate")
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

func TestRenewalAttemptsEndAtTheirDeadline(t *testing.T) {
	c := newCreds(t)
	issued, err := pki.IssueNode(c.nodeIssuer, pki.NodeNames{CommonName: "w1", DNSNames: []string{"w1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w1 := loadedCertificate(t, c, issued)
	// An issuer that never answers, as a silent peer does, gives up once the attempt's context ends.
	r := NewNodeRenewal(w1, func(ctx context.Context, _ []byte) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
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
			t.Error("an attempt with a silent issuer succeeded")
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("an attempt with a silent issuer still runs after %v", time.Since(start))
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the attempt ended after %v, want about its deadline of %v", elapsed, r.Timeout)
	}
	testwait.Eventually(t, "the failed attempt to be the renewal's problem", func() bool {
		return strings.HasPrefix(r.Problem(), "renewal failing: ")
	})
	cancel()
	<-done

	// The attempt's goroutines are gone.
	testwait.Eventually(t, fmt.Sprintf("%d goroutines at most, as before the attempt", before), func() bool { return runtime.NumGoroutine() <= before })
}

// A certificate delivered while a renewal runs, as by chalkctl node renew, stays: the renewal
// ends without replacing it and without failing.
func TestRenewalKeepsACertificateDeliveredMeanwhile(t *testing.T) {
	c := newCreds(t)
	names := pki.NodeNames{CommonName: "w1", DNSNames: []string{"w1"}}
	issued, err := pki.IssueNode(c.nodeIssuer, names, time.Now().Add(-30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	cert := loadedCertificate(t, c, issued)
	delivered, err := pki.IssueNode(c.nodeIssuer, names, time.Now().Add(-15*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	r := NewNodeRenewal(cert, func(_ context.Context, request []byte) (string, error) {
		if err := cert.Replace(delivered.Certificate, delivered.Key, time.Now()); err != nil {
			t.Fatal(err)
		}
		return signRequest(c.nodeIssuer, names, request, time.Now())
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

// signRequest issues a node certificate of nodeIssuer for the key of a PKCS #10 request, for the
// names given, as an issuer does.
func signRequest(nodeIssuer pki.CertKey, names pki.NodeNames, request []byte, now time.Time) (string, error) {
	csr, err := x509.ParseCertificateRequest(request)
	if err != nil {
		return "", err
	}
	return pki.SignNode(nodeIssuer, names, csr.PublicKey.(*ecdsa.PublicKey), now)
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
