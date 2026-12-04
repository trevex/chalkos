package chalkd

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/contract"
	"github.com/trevex/chalkos/pkg/orchestration"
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
	if resp.Secrets != nil {
		t.Errorf("an image without secrets.json declares %q", resp.Secrets)
	}
	declarations := []byte(`{"apiVersion": "secrets.chalkos.dev/v1alpha1", "flavor": "kubernetes"}`)
	writeContract(t, s, contract.SecretsFile, string(declarations))
	if resp, err = s.Contract(context.Background(), &nodev1.ContractRequest{}); err != nil || string(resp.Secrets) != string(declarations) {
		t.Errorf("secrets = %q, %v; want the image's secrets.json", resp.GetSecrets(), err)
	}
	// An empty secrets.json reaches chalkctl as one, which its preflight refuses, apart from none.
	writeContract(t, s, contract.SecretsFile, "")
	if resp, err = s.Contract(context.Background(), &nodev1.ContractRequest{}); err != nil || resp.Secrets == nil {
		t.Errorf("secrets = %#v, %v; want the image's empty secrets.json", resp.GetSecrets(), err)
	}
	for _, sent := range [][]byte{nil, {}} {
		data, err := proto.Marshal(&nodev1.ContractResponse{Secrets: sent})
		var got nodev1.ContractResponse
		if err == nil {
			err = proto.Unmarshal(data, &got)
		}
		if err != nil || (got.Secrets == nil) != (sent == nil) {
			t.Errorf("secrets %#v arrive as %#v, %v", sent, got.Secrets, err)
		}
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

// The contract carries the image's orchestration.json and hooks.json and their digest, and the
// staged image's contract comes from its store.
func TestContractOrchestration(t *testing.T) {
	s, _ := stagedServer(t, map[string][]byte{"staged.json": []byte(`{"staged": true}`)})
	resp, err := s.Contract(context.Background(), &nodev1.ContractRequest{})
	if err != nil || resp.Orchestration != nil || resp.Hooks != nil || resp.DescriptorDigest != "" {
		t.Fatalf("an image without orchestration: %v, %v", resp, err)
	}
	if err := os.WriteFile(contractFile(s, "orchestration.json"), []byte(`{"o": 1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(contractFile(s, "hooks.json"), []byte(`{"h": 1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err = s.Contract(context.Background(), &nodev1.ContractRequest{})
	if err != nil || string(resp.Orchestration) != `{"o": 1}` || string(resp.Hooks) != `{"h": 1}` || resp.DescriptorDigest != orchestration.Digest(resp.Orchestration, resp.Hooks) {
		t.Fatalf("the running image's: %v, %v", resp, err)
	}

	// The staged image's store, /nix/store/x, holds its schemas, hooks.json, flavor and os-release.
	img := fakeImageSlots(t, s).read
	var root string
	if err := img(context.Background(), stagedImage, func(st imageStore, system string) error {
		root = filepath.Join(string(st.(dirStore)), system)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "etc/chalkos/hooks.json"), `{"staged": 1}`)
	write(t, filepath.Join(root, "etc/chalkos/flavor"), "acmedb\n")
	write(t, filepath.Join(root, "etc/os-release"), "CHALKOS_IMAGE=next-metal\nCHALKOS_PLATFORM=metal\n")
	resp, err = s.Contract(context.Background(), &nodev1.ContractRequest{Staged: true})
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Schemas["staged.json"]) != `{"staged": true}` || len(resp.Schemas) != 1 || resp.Flavor != "acmedb" || resp.Image != "next-metal" || resp.Platform != "metal" {
		t.Errorf("the staged image's: %v", resp)
	}
	if resp.Orchestration != nil || string(resp.Hooks) != `{"staged": 1}` || resp.DescriptorDigest != orchestration.Digest(nil, []byte(`{"staged": 1}`)) {
		t.Errorf("the staged image's orchestration: %v", resp)
	}
}

// Without a staged image, its contract is NOT_FOUND.
func TestContractStagedWithoutAStagedImage(t *testing.T) {
	s, _ := configServer(t)
	_, err := s.Contract(context.Background(), &nodev1.ContractRequest{Staged: true})
	if codeOf(err) != connect.CodeNotFound || !strings.Contains(err.Error(), "no image is staged in the inactive slot") {
		t.Errorf("err = %v", err)
	}
}

// The staged contract is read under the lock of upgrades: while one runs, the call is ABORTED.
func TestContractStagedDuringAnUpgrade(t *testing.T) {
	s, _ := stagedServer(t, nil)
	s.upgrading.Lock()
	defer s.upgrading.Unlock()
	_, err := s.Contract(context.Background(), &nodev1.ContractRequest{Staged: true})
	if codeOf(err) != connect.CodeAborted || !strings.Contains(err.Error(), "ask for the staged contract once it ended") {
		t.Errorf("err = %v", err)
	}
}
