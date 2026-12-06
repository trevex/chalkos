package sdk_test

import (
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
)

// An artifact's contract carries the image's orchestration.json and hooks.json and their digest.
func TestArtifactContractOrchestration(t *testing.T) {
	a := &ociimage.Artifact{Reference: "r.io/x@sha256:00", Contract: ociimage.Contract{
		Schemas:       map[string][]byte{"fixed.example.org_v1_Net.json": []byte(netSchema)},
		Orchestration: []byte(`{"o": 1}`),
		Hooks:         []byte(`{"h": 1}`),
	}}
	c, err := sdk.ArtifactContract(nil, a)
	if err != nil {
		t.Fatal(err)
	}
	if string(c.Orchestration) != `{"o": 1}` || string(c.Hooks) != `{"h": 1}` || c.DescriptorDigest != orchestration.Digest(c.Orchestration, c.Hooks) {
		t.Errorf("contract %+v", c)
	}
	a.Contract.Orchestration, a.Contract.Hooks = nil, nil
	if c, err := sdk.ArtifactContract(nil, a); err != nil || c.DescriptorDigest != "" {
		t.Errorf("without orchestration: %q, %v", c.DescriptorDigest, err)
	}
}

func TestContractDeclarations(t *testing.T) {
	d, err := sdk.Contract{}.Declarations()
	if d != nil || err != nil {
		t.Errorf("Declarations of an image without secrets.json = %v, %v; want none", d, err)
	}
	c := sdk.Contract{Secrets: []byte(`{"apiVersion": "secrets.chalkos.dev/v1alpha1", "flavor": "acmedb",
		"materials": {"clusterToken": {"type": "random", "bytes": 32}}}`)}
	if d, err = c.Declarations(); err != nil || d.Materials["clusterToken"].Bytes != 32 {
		t.Errorf("Declarations = %+v, %v", d, err)
	}
	c.Secrets = []byte(`{"apiVersion": "secrets.chalkos.dev/v1alpha1", "flavor": "acmedb", "materials": {"x": {"type": "x509"}}}`)
	if _, err := c.Declarations(); err == nil || !strings.Contains(err.Error(), "secrets.json") {
		t.Errorf("Declarations of an invalid secrets.json = %v, want an error naming secrets.json", err)
	}
	// A secrets.json that is there but empty declares nothing only by mistake.
	c.Secrets = []byte{}
	if _, err := c.Declarations(); err == nil || !strings.Contains(err.Error(), "secrets.json") {
		t.Errorf("Declarations of an empty secrets.json = %v, want an error naming secrets.json", err)
	}
}
