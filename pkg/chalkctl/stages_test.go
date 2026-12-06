package chalkctl

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
)

// The config of a stage of a run's plan whose config is merge patches is the documents the node
// runs with the patches merged in, checked against the node's image like the fleet documents'.
func TestStageDeliveryPatchesTheRunningDocuments(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{"hostname": "old"}`))
	addr := ta.startNode(t, s)
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	var f nodeFlags
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	f.Register(fs)
	if err := fs.Parse([]string{"--fleet", ta.fleetFile, "--address", addr, "--secrets", ta.dir + "/secrets.json"}); err != nil {
		t.Fatal(err)
	}
	tgt, err := ta.app.target(context.Background(), f, "n1")
	if err != nil {
		t.Fatal(err)
	}
	conn, err := tgt.Dial()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ct, err := sdk.NodeContract(context.Background(), conn, tgt.cluster.flavors, "n1")
	if err != nil {
		t.Fatal(err)
	}
	patches := []orchestration.StagePatch{{Kind: "Network", Name: "10-uplink", Patch: map[string]any{"spec": map[string]any{"network": map[string]any{"address": []any{"10.0.0.12/24"}}}}}}
	d, docs, err := tgt.cluster.stageDeliveryFor(context.Background(), conn, "n1", ct, patches)
	if err != nil {
		t.Fatal(err)
	}
	if d.Version == ta.configVersion(t) {
		t.Errorf("the stage's config is the fleet documents' %s", d.Version)
	}
	var network string
	for _, doc := range docs {
		if doc.Kind == "Network" {
			data, _ := json.Marshal(doc.Object["spec"])
			network = string(data)
		}
	}
	if !strings.Contains(network, `"address":["10.0.0.12/24"]`) {
		t.Errorf("Network %s", network)
	}
	if _, _, err := tgt.cluster.stageDeliveryFor(context.Background(), conn, "n1", ct, []orchestration.StagePatch{{Kind: "Network", Name: "nope", Patch: map[string]any{}}}); err == nil || !strings.Contains(err.Error(), "a patch of Network nope, which the node does not run") {
		t.Errorf("err = %v", err)
	}
}
