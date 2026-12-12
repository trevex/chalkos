package chalkd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/installstate"
	"github.com/chalkos-dev/chalkos/pkg/nodetrust"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// TestPublishNode publishes the node's trust and certificate for the flavor's services, and,
// once the certificate changes, publishes it again and renews and restarts the units granted
// node, but not for a change of trust alone.
func TestPublishNode(t *testing.T) {
	c := newCreds(t)
	s, r := newTestServer(t, normal, vda)
	s.Certificate = loadedCertificate(t, c, c.node)
	s.Loader.NodeCertificate = filepath.Join(nodeCertificateDir(t, c), installstate.NodeCertificateFile)
	writeContract(t, s, contract.SecretsFile, `{"apiVersion": "secrets.chalkos.dev/v1alpha1", "grantTo": {"agent.service": ["node"]}}`)
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "systemctl show", Out: "Id=agent.service\nActiveState=active\nInactiveExitTimestampMonotonic=1\n"})
	if err := s.PublishNode(); err != nil {
		t.Fatal(err)
	}
	trust, err := nodetrust.Load(s.nodeDir())
	if err != nil || trust.Cluster != "lab" {
		t.Fatalf("published trust %+v, %v", trust, err)
	}
	if got, _ := os.ReadFile(filepath.Join(s.nodeDir(), nodetrust.CertificateFile)); strings.Contains(string(got), "PRIVATE KEY") || !strings.Contains(string(got), "CERTIFICATE") {
		t.Errorf("node.pem = %s", got)
	}

	renewed, err := pki.IssueNode(c.nodeIssuer, pki.NamesOf(s.Certificate.Current().Leaf), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	write(t, s.Loader.NodeCertificate, renewed.Certificate+renewed.Key)
	if err := s.Certificate.Replace(renewed.Certificate, renewed.Key, time.Now()); err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(filepath.Join(s.Loader.RunDir, "materials", "agent.service", "node.key.pem"))
	if err != nil || string(key) != renewed.Key {
		t.Errorf("the granted key = %q, %v", key, err)
	}
	if !slices.ContainsFunc(r.Calls, func(call string) bool { return strings.HasPrefix(call, "systemctl try-restart agent.service") }) {
		t.Errorf("agent.service was not restarted: %q", r.Calls)
	}
	if got, _ := os.ReadFile(filepath.Join(s.nodeDir(), nodetrust.CertificateFile)); !strings.Contains(string(got), strings.TrimSpace(strings.SplitAfter(renewed.Certificate, "-----END CERTIFICATE-----")[0])) {
		t.Error("node.pem holds the old certificate")
	}

	calls := len(r.Calls)
	b := c.trust()
	b.Generation = 7
	if err := s.Certificate.ReplaceTrust(b); err != nil {
		t.Fatal(err)
	}
	if trust, err := nodetrust.Load(s.nodeDir()); err != nil || len(trust.NodeIssuers) != 1 {
		t.Errorf("published trust after the trust changed: %+v, %v", trust, err)
	}
	if len(r.Calls) != calls {
		t.Errorf("a change of trust ran %q", r.Calls[calls:])
	}
}
