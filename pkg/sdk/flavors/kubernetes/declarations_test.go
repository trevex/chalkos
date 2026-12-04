package kubernetes

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/materials"
)

// TestKubernetesDeclarationsMatchTheImage checks the declarations the Go tests build Kubernetes
// secrets from against a Kubernetes image's secrets.json, which go-unit and the dev shell name in
// $CHALKOS_TEST_KUBERNETES_SECRETS_JSON.
func TestKubernetesDeclarationsMatchTheImage(t *testing.T) {
	path := os.Getenv("CHALKOS_TEST_KUBERNETES_SECRETS_JSON")
	if path == "" {
		t.Skip("CHALKOS_TEST_KUBERNETES_SECRETS_JSON names no Kubernetes image's secrets.json")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	image, err := materials.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	// Encoded, an empty list and a missing one are the same, as they are to every reader.
	got, _ := json.Marshal(image)
	want, _ := json.Marshal(secretstest.KubernetesDeclarations())
	if string(got) != string(want) {
		t.Errorf("the image declares\n%s\nsecretstest declares\n%s", got, want)
	}
}
