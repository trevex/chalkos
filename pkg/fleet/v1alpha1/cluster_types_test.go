package v1alpha1_test

import (
	"encoding/json"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
)

// A Cluster carries its images, secrets and rotation policy, its status the pinned images and its
// trust, and a Machine names its Cluster; all survive JSON in camelCase, and a deep copy shares
// none of them.
func TestClusterCarriesImagesSecretsAndTrust(t *testing.T) {
	now := metav1.Now().Rfc3339Copy()
	c := &v1alpha1.Cluster{
		Spec: v1alpha1.ClusterSpec{
			Images:         map[string]v1alpha1.Image{"node-kvm": {Source: v1alpha1.ImageSource{OCI: "ghcr.io/example/node-kvm:v1"}}},
			Secrets:        &v1alpha1.SecretsSource{SecretRef: &v1alpha1.LocalRef{Name: "prod-secrets"}},
			RotationPolicy: &v1alpha1.RotationPolicy{Auto: true},
		},
		Status: v1alpha1.ClusterStatus{
			Images: map[string]v1alpha1.ResolvedImage{"node-kvm": {Reference: "ghcr.io/example/node-kvm:v1", Digest: "sha256:3f1c", ResolvedAt: &now}},
			Trust: &v1alpha1.ClusterTrust{
				Generation: 8, CAFingerprints: []string{"sha256:77ef"}, RevocationsVersion: 3,
				Revoked:  []v1alpha1.RevokedName{{Name: "w7", IssuedBefore: now, Reason: "disk"}},
				Retired:  []string{"w3"},
				Pending:  []v1alpha1.PendingRevocation{{Name: "w7", Recorded: now}},
				Rotation: &v1alpha1.RecordedRotation{Target: "prod/node-issuer", Phase: "accept", Begun: now},
				Expiries: []v1alpha1.CAExpiry{{Target: "prod/ca", NotAfter: now, RenewAt: now}},
			},
		},
	}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"images"`, `"secretRef"`, `"rotationPolicy"`, `"caFingerprints"`, `"revocationsVersion"`, `"issuedBefore"`, `"renewAt"`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("JSON lacks %s: %s", key, data)
		}
	}
	var back v1alpha1.Cluster
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.Status.Trust.Generation != 8 || back.Spec.Images["node-kvm"].Source.OCI == "" {
		t.Errorf("round trip = %+v", back)
	}
	got := back.Status.Images["node-kvm"]
	if got.Digest != "sha256:3f1c" || !got.ResolvedAt.Equal(&now) {
		t.Errorf("status.images = %+v", back.Status.Images)
	}
	cc := c.DeepCopy()
	cc.Spec.Images["node-kvm"] = v1alpha1.Image{}
	cc.Status.Images["other"] = v1alpha1.ResolvedImage{}
	cc.Status.Trust.Retired[0] = "x"
	if c.Spec.Images["node-kvm"].Source.OCI == "" || len(c.Status.Images) != 1 || c.Status.Trust.Retired[0] != "w3" {
		t.Error("the deep copy shares the images or the trust")
	}

	m := v1alpha1.Machine{Spec: v1alpha1.MachineSpec{ClusterRef: v1alpha1.LocalRef{Name: "prod"}, PoolRef: v1alpha1.LocalRef{Name: "workers"}}}
	md, _ := json.Marshal(m)
	if !strings.Contains(string(md), `"clusterRef":{"name":"prod"}`) {
		t.Errorf("Machine JSON = %s", md)
	}
}

// A Cluster's bootstrap clients survive JSON in camelCase and a deep copy shares none of them.
func TestClusterCarriesBootstrapClients(t *testing.T) {
	c := &v1alpha1.Cluster{Spec: v1alpha1.ClusterSpec{BootstrapClients: []v1alpha1.BootstrapClient{
		{SecretRef: &v1alpha1.LocalRef{Name: "prod-installer"}},
		{File: &v1alpha1.BootstrapClientFile{Path: "bootstrap/prod-installer.pem"}},
	}}}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"bootstrapClients":[{"secretRef":{"name":"prod-installer"}},{"file":{"path":"bootstrap/prod-installer.pem"}}]`; !strings.Contains(string(data), want) {
		t.Errorf("JSON = %s, want %s in it", data, want)
	}
	cc := c.DeepCopy()
	cc.Spec.BootstrapClients[0].SecretRef.Name = "x"
	cc.Spec.BootstrapClients[1].File.Path = "x"
	if c.Spec.BootstrapClients[0].SecretRef.Name != "prod-installer" || c.Spec.BootstrapClients[1].File.Path != "bootstrap/prod-installer.pem" {
		t.Error("the deep copy shares the bootstrap clients")
	}
}
