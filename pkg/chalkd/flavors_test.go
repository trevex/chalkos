package chalkd

import (
	"context"
	"testing"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/flavor"
)

// chalktestSystemFacts is the file of the flavor facts in an image's NixOS system.
const chalktestSystemFacts = "etc/chalkos/" + contract.FlavorFactsFile

// withFacts gives s's running image the flavor facts given, as its contract's flavor-facts.json.
func withFacts(t *testing.T, s *Server, facts string) {
	t.Helper()
	writeContract(t, s, contract.FlavorFactsFile, facts)
}

// Info and Contract name the image's flavor, none for a plain image.
func TestInfoAndContractNameTheFlavor(t *testing.T) {
	for _, want := range []string{flavor.None, "chalktest"} {
		s, _ := newTestServer(t, normal, vda)
		s.Flavor = want
		info, err := s.Info(context.Background(), &nodev1.InfoRequest{})
		if err != nil {
			t.Fatal(err)
		}
		contract, err := s.Contract(context.Background(), &nodev1.ContractRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if info.Flavor != want || contract.Flavor != want {
			t.Errorf("flavor %q in Info and %q in Contract, want %q", info.Flavor, contract.Flavor, want)
		}
	}
}
