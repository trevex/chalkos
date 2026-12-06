package chalkctl

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	imagecontract "github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
)

// unpinnedDemo is the warning of the Demo document withUnpinnedImage gives n1, whose image names
// a tag but no digest.
const unpinnedDemo = `Demo "d": image: registry.example.org/demo:v1 names a tag but no digest, so nodes pull whatever the tag points to when they pull; pin it as registry.example.org/demo:v1@sha256:<digest>`

// withUnpinnedImage gives the test image, and the node s when not nil, the Demo kind with an
// image reference, and n1 a Demo document whose image names a tag but no digest.
func withUnpinnedImage(t *testing.T, ta *testApp, s *chalkd.Server) {
	t.Helper()
	var schema map[string]any
	if err := json.Unmarshal([]byte(demoSchema(t)), &schema); err != nil {
		t.Fatal(err)
	}
	spec := schema["properties"].(map[string]any)["spec"].(map[string]any)
	spec["properties"].(map[string]any)["image"] = map[string]any{"type": "string", "format": "image-reference"}
	data, err := json.Marshal(schema)
	if err != nil {
		t.Fatal(err)
	}
	const file = "demo.example.org_v1alpha1_Demo.json"
	writeFile(t, filepath.Join(ta.dir, "images", "test-metal", "schemas", file), string(data))
	if s != nil {
		sdktest.WriteContract(t, s, filepath.Join(imagecontract.SchemasDir, file), string(data))
	}
	ta.writeNode(t, n1SystemDisk, n1Network, "apiVersion: demo.example.org/v1alpha1\nkind: Demo\nmetadata: {name: d}\nspec: {name: d, image: registry.example.org/demo:v1}\n")
}

// validate warns of an image that names a tag but no digest, and the node is valid all the same.
func TestValidateWarnsOfUnpinnedImages(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	withUnpinnedImage(t, ta, nil)
	if err := ta.run(context.Background(), []string{"validate", "--fleet", ta.fleetFile}); err != nil {
		t.Fatal(err)
	}
	if want := "warning: node n1: " + unpinnedDemo + "\n"; ta.stderr.String() != want {
		t.Errorf("stderr = %q, want %q", ta.stderr, want)
	}
	if !strings.Contains(ta.stdout.String(), "n1: valid") {
		t.Errorf("stdout = %q, want n1 valid", ta.stdout)
	}
}

// config apply warns of an image that names a tag but no digest, and delivers the config all the
// same.
func TestApplyConfigWarnsOfUnpinnedImages(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	withUnpinnedImage(t, ta, s)
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if want := "chalkctl: warning: n1: " + unpinnedDemo + "\n"; ta.stderr.String() != want {
		t.Errorf("stderr = %q, want %q", ta.stderr, want)
	}
	if !strings.Contains(ta.stdout.String(), "n1 runs config "+ta.configVersion(t)) {
		t.Errorf("stdout = %q, want the config delivered", ta.stdout)
	}
}
