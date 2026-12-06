package chalkd

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/renewal"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/pki"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/testwait"
	"github.com/trevex/chalkos/pkg/tool"
	"github.com/trevex/chalkos/pkg/tool/tooltest"
)

func status(t *testing.T, s *Server) *nodev1.StatusResponse {
	t.Helper()
	resp, err := s.Status(context.Background(), &nodev1.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func certificateNames(list []*nodev1.CertificateStatus) []string {
	var names []string
	for _, c := range list {
		names = append(names, c.Name)
	}
	return names
}

// The node's certificates show without a problem until a renewal fails, which shows with the
// certificate it renews.
func TestStatusCertificatesShowAFailingRenewal(t *testing.T) {
	s, _ := installedServer(t, section("", ""), false)
	withNodeCertificate(t, s)
	st := status(t, s)
	want := []string{"node", "OS CA"}
	if got := certificateNames(st.Certificates); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("certificates %v, want %v", got, want)
	}
	for _, c := range st.Certificates {
		if c.Problem != "" || !c.NotAfter.AsTime().After(time.Now()) {
			t.Errorf("%s: expires %v, problem %q", c.Name, c.NotAfter.AsTime(), c.Problem)
		}
	}

	// A failing renewal shows with the certificate it renews.
	s.Renewal = NewNodeRenewal(s.Certificate, func(context.Context, []byte) (string, error) {
		return "", errors.New("connection refused")
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Renewal.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	s.Renewal.Force()
	testwait.Eventually(t, "the renewal to fail", func() bool { return s.Renewal.Problem() != "" })
	wantProblem := "renewal failing: connection refused; expires " + s.Certificate.Current().Leaf.NotAfter.UTC().Format(time.RFC3339)
	if got := status(t, s).Certificates[0]; got.Problem != wantProblem {
		t.Errorf("node certificate problem %q, want %q", got.Problem, wantProblem)
	}
}

func TestStatusCertificatesOfAPlainNode(t *testing.T) {
	s, _ := installedServer(t, section("", ""), false)
	withNodeCertificate(t, s)
	st := status(t, s)
	if got := certificateNames(st.Certificates); strings.Join(got, ",") != "node,OS CA" {
		t.Errorf("certificates %v", got)
	}
}

// A node whose image has no issuer renews its node certificate only when told to, so once it is
// due, or expired, the status says so and names the command with the node's name; with the
// renewal running as in normal mode or without it.
func TestStatusNamesTheNodeToRenew(t *testing.T) {
	s, _ := installedServer(t, section("", ""), false)
	withNodeCertificate(t, s)
	leaf := s.Certificate.Current().Leaf
	date := leaf.NotAfter.UTC().Format(time.DateOnly)
	for _, r := range []*renewal.Renewal{nil, NewNodeRenewal(s.Certificate, nil)} {
		s.Renewal = r
		due := s.certificates(time.Now().Add(pki.LeafValidity * 3 / 4))[0]
		if want := "the node certificate expires on " + date + "; this image cannot renew it on its own; run chalkctl node renew n1"; due.Name != "node" || due.Problem != want {
			t.Errorf("due, renewal %v: problem %q, want %q", r != nil, due.Problem, want)
		}
		expired := s.certificates(leaf.NotAfter.Add(time.Hour))[0]
		if want := "the node certificate expired on " + date + "; this image cannot renew it on its own; run chalkctl node renew n1"; expired.Problem != want {
			t.Errorf("expired, renewal %v: problem %q, want %q", r != nil, expired.Problem, want)
		}
		if fresh := s.certificates(time.Now())[0]; fresh.Problem != "" {
			t.Errorf("not due, renewal %v: problem %q", r != nil, fresh.Problem)
		}
	}
}

func TestParseTracking(t *testing.T) {
	synced, err := parseTracking([]byte("C0A80001,10.0.2.2,2,1791460000.123456789,0.000012345,0.000001000,0.000020000,-12.345,0.001,0.020,0.010000000,0.001000000,64.4,Normal\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !synced.Synchronised || synced.Source != "10.0.2.2" || synced.OffsetSeconds != -0.000012345 {
		t.Errorf("synchronised: %+v", synced)
	}
	unsynced, err := parseTracking([]byte("00000000,,0,0.000000000,0.000000000,0.000000000,0.000000000,0.000,0.000,0.000,1.000000000,1.000000000,0.0,Not synchronised\n"))
	if err != nil {
		t.Fatal(err)
	}
	if unsynced.Synchronised || unsynced.Source != "" {
		t.Errorf("not synchronised: %+v", unsynced)
	}
	if _, err := parseTracking([]byte("506 Cannot talk to daemon\n")); err == nil {
		t.Error("parsed chronyc's error")
	}
}

func TestStatusTime(t *testing.T) {
	s, r := installedServer(t, section("", ""), false)
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "chronyc -n -c tracking", Out: "C0A80001,10.0.2.2,2,1791460000.1,-0.5,0,0,0,0,0,0,0,64,Normal\n"})
	if st := status(t, s).Time; !st.Synchronised || st.Source != "10.0.2.2" || st.OffsetSeconds != 0.5 || st.Error != "" {
		t.Errorf("time = %+v", st)
	}
}

func TestStatusNamesTheOSCA(t *testing.T) {
	s, _ := installedServer(t, section("", ""), false)
	// Issued so long ago that it expires within the year; the node trusts it besides its own.
	osCA, err := pki.NewOSCA(time.Now().Add(-pki.CAValidity + 100*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	own, _ := testOSCA()
	write(t, filepath.Join(s.Paths.StateDir, "chalkd", CAFile), pki.Bundle(own.Certificate, osCA.Certificate))
	withNodeCertificate(t, s)
	expiring, _ := pki.ParseCertificate([]byte(osCA.Certificate))
	var named bool
	for _, c := range status(t, s).Certificates {
		if c.Name == "OS CA" && c.Fingerprint == pki.Fingerprint(expiring.Raw) {
			named = strings.HasPrefix(c.Problem, "OS CA expires ")
		}
	}
	if !named {
		t.Error("the expiring OS CA's problem does not name it as the other CAs' do")
	}
}

// chronyc fails on every status while chronyd is down; its standard error shows once, in the
// status, and not in chalkd's log on each call.
func TestStatusTimeWhileChronydIsDown(t *testing.T) {
	s, r := installedServer(t, section("", ""), false)
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "chronyc -n -c tracking", Err: &tool.Error{Command: "chronyc -n -c tracking", Code: 1, Stderr: "506 Cannot talk to daemon\n"}})
	st := status(t, s).Time
	if strings.Count(st.Error, "506 Cannot talk to daemon") != 1 {
		t.Errorf("time error %q, want chronyc's message once", st.Error)
	}
	if c, _ := r.Cmd("chronyc -n -c tracking"); !c.Quiet {
		t.Error("chronyc's standard error went to chalkd's log")
	}
}

func TestParseTrackingReadsTheLeapStatusField(t *testing.T) {
	// A later chrony may add fields after the leap status.
	st, err := parseTracking([]byte("C0A80001,10.0.2.2,2,1791460000.1,0,0,0,0,0,0,0,0,64,Not synchronised,0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Synchronised {
		t.Errorf("synchronised with leap status %q", "Not synchronised")
	}
}

// certificatesFlavor is a flavor that reports a certificate and a CA of its own.
type certificatesFlavor struct{}

func (f certificatesFlavor) Flavor() sdkflavor.Flavor             { return f }
func (certificatesFlavor) Name() string                           { return "example" }
func (certificatesFlavor) Register(*connect.Server)               {}
func (certificatesFlavor) Permissions() map[string]rpc.Permission { return nil }
func (certificatesFlavor) Start(context.Context) error            { return nil }
func (certificatesFlavor) Certificates(context.Context, time.Time) ([]*nodev1.CertificateStatus, []*nodev1.TrustStatus) {
	return []*nodev1.CertificateStatus{{Name: "example"}}, []*nodev1.TrustStatus{{Name: "example CA"}}
}

// Status reports the node's own certificates and the OS CAs first, and the active flavor's after
// them.
func TestStatusAppendsTheFlavorsCertificates(t *testing.T) {
	s, _ := installedServer(t, section("", ""), false)
	withNodeCertificate(t, s)
	reg, err := flavor.NewRegistry("example", false, certificatesFlavor{})
	if err != nil {
		t.Fatal(err)
	}
	s.Plugins = reg
	st := status(t, s)
	if got := certificateNames(st.Certificates); strings.Join(got, ",") != "node,OS CA,example" {
		t.Errorf("certificates %v, want node, OS CA, example", got)
	}
	var trust []string
	for _, tr := range st.Trust {
		trust = append(trust, tr.Name)
	}
	if strings.Join(trust, ",") != "OS CA,node CA,example CA" {
		t.Errorf("trust %v, want OS CA, node CA, example CA", trust)
	}
}
