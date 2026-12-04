package sdk_test

import (
	"testing"

	"github.com/trevex/chalkos/pkg/ociimage"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/sdk"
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
