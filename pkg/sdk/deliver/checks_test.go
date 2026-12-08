package deliver_test

import (
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver/delivertest"
	"github.com/chalkos-dev/chalkos/pkg/storage"
)

// TestCheckDeclaredWithoutSecrets checks that a delivery without secrets checks no declared
// material, and that an image whose secrets.json does not parse is refused with secrets.
func TestCheckDeclaredWithoutSecrets(t *testing.T) {
	c := delivertest.Cluster(t, "n1")
	if w, err := deliver.CheckDeclared(c, nil, "test-metal", sdk.Contract{Secrets: []byte{}}); w != nil || err != nil {
		t.Errorf("CheckDeclared without secrets = %q, %v", w, err)
	}
	s := secretstest.Cluster(t, "lab", time.Now())
	if _, err := deliver.CheckDeclared(c, &s, "test-metal", sdk.Contract{Secrets: []byte{}}); err == nil || !strings.HasPrefix(err.Error(), "the image test-metal: parse secrets.json: ") {
		t.Errorf("CheckDeclared of an unparsable secrets.json = %v", err)
	}
}

// TestImageLabel names an image by its name and the first 12 hex digits of its root hash.
func TestImageLabel(t *testing.T) {
	if got := deliver.ImageLabel("test-metal", nil); got != "test-metal" {
		t.Errorf("ImageLabel without a root hash = %q", got)
	}
	if got := deliver.ImageLabel("test-metal", []byte{0xab, 0xab, 0xab, 0xab, 0xab, 0xab, 0xab}); !strings.HasPrefix(got, "test-metal@abababababab") {
		t.Errorf("ImageLabel = %q", got)
	}
}

// TestCheckCutoffWithoutSecrets passes every node: no secrets, no cutoffs.
func TestCheckCutoffWithoutSecrets(t *testing.T) {
	if r, err := deliver.CheckCutoff(t.Context(), nil, nil, "n1", false); r != nil || err != nil {
		t.Errorf("CheckCutoff = %v, %v", r, err)
	}
}

// TestFailedUnitsWarning names the failed units a trial does not leave out.
func TestFailedUnitsWarning(t *testing.T) {
	if got := deliver.FailedUnitsWarning([]string{"a.service"}, []string{"a.service"}); got != "" {
		t.Errorf("FailedUnitsWarning = %q", got)
	}
	if got := deliver.FailedUnitsWarning([]string{"a.service", "b.service"}, nil); !strings.HasPrefix(got, "units failed already: a.service, b.service; ") {
		t.Errorf("FailedUnitsWarning = %q", got)
	}
}

// TestFallbackNeeded enrolls the fallback on a new TPM2 volume or the one a reset recreates.
func TestFallbackNeeded(t *testing.T) {
	s := storage.Section{Fallback: storage.FallbackRecoveryKey, Volumes: map[string]storage.Volume{"data": {Encryption: storage.EncryptionTPM2}}}
	if !deliver.FallbackNeeded(s, nil, "") || deliver.FallbackNeeded(s, []string{"data"}, "") || !deliver.FallbackNeeded(s, []string{"data"}, "data") {
		t.Error("FallbackNeeded")
	}
}

// TestSecretsCluster takes the cluster's name, or the secrets' only cluster without one, and
// refuses a nameless cluster's node when the secrets hold several.
func TestSecretsCluster(t *testing.T) {
	s := secretstest.Cluster(t, "lab", time.Now())
	partial := deliver.NewCluster(nil, nil, nil, nil)
	if got := deliver.SecretsCluster(partial, s); got != "lab" {
		t.Errorf("SecretsCluster = %q", got)
	}
	secretstest.AddCluster(t, &s, "edge", time.Now())
	if got := deliver.SecretsCluster(partial, s); got != "" {
		t.Errorf("SecretsCluster of two clusters = %q", got)
	}
	if err := deliver.RequireSecretsCluster(partial, s, "n1"); err == nil || !strings.HasPrefix(err.Error(), "the secrets file holds the clusters ") {
		t.Errorf("RequireSecretsCluster = %v", err)
	}
	if err := deliver.RequireSecretsCluster(delivertest.Cluster(t, "n1"), s, "n1"); err != nil {
		t.Errorf("RequireSecretsCluster of a named cluster = %v", err)
	}
}

// TestRetiredListed refuses a cluster whose fleet documents list a retired name, naming the
// document that declares it, and checks nothing of a partial cluster.
func TestRetiredListed(t *testing.T) {
	c := delivertest.Cluster(t, "n1")
	s := secretstest.Cluster(t, "lab", time.Now())
	if err := deliver.RetiredListed(c, s); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Retire("n1"); err != nil {
		t.Fatal(err)
	}
	err := deliver.RetiredListed(c, s)
	if err == nil || !strings.HasPrefix(err.Error(), "n1 is retired, but MachinePool lab (") || !strings.HasSuffix(err.Error(), " declares it; remove it from the fleet documents") {
		t.Errorf("RetiredListed = %v", err)
	}
	if err := deliver.RetiredListed(deliver.NewCluster(nil, nil, nil, nil), s); err != nil {
		t.Errorf("RetiredListed of a partial cluster = %v", err)
	}
}
