package chalkd

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
)

func TestContract(t *testing.T) {
	s, _ := newTestServer(t, maintenance, vda)
	resp, err := s.Contract(context.Background(), &nodev1.ContractRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resp.Schemas, fixtureSchemas(t)) || resp.FlavorFacts != nil {
		t.Errorf("contract = %d schemas and flavor facts %v, want the image's schemas alone", len(resp.Schemas), resp.FlavorFacts)
	}
	if m := resp; m.Image != "worker-metal" || m.Platform != "metal" {
		t.Errorf("contract of the image %q on %q, want the os-release's worker-metal and metal", m.Image, m.Platform)
	}
	kubernetesImage(t, s)
	if resp, err = s.Contract(context.Background(), &nodev1.ContractRequest{}); err != nil || resp.FlavorFacts == nil {
		t.Fatalf("flavor facts = %v, %v; want the image.json", resp.GetFlavorFacts(), err)
	}
	var facts kubernetesv1.ImageFacts
	if err := resp.FlavorFacts.UnmarshalTo(&facts); err != nil || string(facts.ImageJson) != kubernetestest.Image {
		t.Errorf("image.json = %q, %v", facts.ImageJson, err)
	}
}

// TestContractRefusedOnTheInstaller refuses the installer's own schemas, which are not those of
// the image it installs.
func TestContractRefusedOnTheInstaller(t *testing.T) {
	s, _ := newTestServer(t, maintenance, vda)
	s.Installer = true
	_, err := s.Contract(context.Background(), &nodev1.ContractRequest{})
	if codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "take the schemas from the image you install") {
		t.Errorf("err = %v", err)
	}
}
