package chalkctl

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/outputs"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// reservedPlugin is a flavor that links the validator reserved, which an image with Network
// documents runs: it refuses a Network address of 10.0.0.99, and records what it read.
type reservedPlugin struct{ read *[]byte }

func (p reservedPlugin) Flavor() sdkflavor.Flavor { return p }
func (reservedPlugin) Name() string               { return "reserved" }

func (p reservedPlugin) Validators(s *schema.Schemas) []outputs.LinkedValidator {
	if !slices.ContainsFunc(s.Kinds(), func(k schema.Kind) bool { return k.Kind == "Network" }) {
		return nil
	}
	return []outputs.LinkedValidator{{Name: "reserved", Inputs: []string{"Network"}, Validate: func(stdin []byte) ([]refusals.Refusal, error) {
		*p.read = stdin
		var in struct {
			Documents struct {
				Network []struct {
					Metadata struct{ Name string }
					Spec     struct {
						Network struct{ Address []string }
					}
				}
			}
		}
		if err := json.Unmarshal(stdin, &in); err != nil {
			return nil, err
		}
		var rs []refusals.Refusal
		for _, n := range in.Documents.Network {
			if i := slices.Index(n.Spec.Network.Address, "10.0.0.99/24"); i >= 0 {
				rs = append(rs, refusals.Refusal{Kind: "Network", Name: n.Metadata.Name, Path: "spec.network.address[" + strconv.Itoa(i) + "]", Message: "10.0.0.99 is the lab's reserved address"})
			}
		}
		return rs, nil
	}}}
}

// withPlugin builds chalkctl with p for the test, beside its flavors.
func (ta *testApp) withPlugin(p flavor.Plugin) {
	ta.setFlavors(append(slices.Clone(ta.flavors), p))
}

// chalkctl validate runs the validators its flavors link on each node's config, as the node would.
func TestValidateRunsLinkedValidators(t *testing.T) {
	var read []byte
	ta := newTestApp(t)
	ta.withPlugin(reservedPlugin{&read})
	ta.withoutSecrets(t)
	path := writeFleet(t, ta.dir)
	if err := ta.run(context.Background(), []string{"validate", "--fleet", path}); err != nil {
		t.Fatal(err)
	}
	var in struct {
		Node      struct{ Name string }
		Documents map[string][]map[string]any
	}
	if err := json.Unmarshal(read, &in); err != nil || in.Node.Name != "n1" || len(in.Documents) != 1 || len(in.Documents["Network"]) != 1 {
		t.Errorf("the validator read %s: %v", read, err)
	}
	reserved := strings.Replace(n1Network, "10.0.0.11/24", "10.0.0.99/24", 1)
	path = writeFleet(t, ta.dir, n1SystemDisk, reserved)
	err := ta.run(context.Background(), []string{"validate", "--fleet", path})
	if want := "node n1: the config is refused: Network/10-uplink: spec.network.address[0]: 10.0.0.99 is the lab's reserved address"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("validate = %v, want %q", err, want)
	}
}
