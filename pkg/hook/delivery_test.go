package hook

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
)

// TestDeliveryCheck checks that a delivery check is a read hook whose arguments are the delivery
// schema, and that it decodes a delivery as chalkd sends one.
func TestDeliveryCheck(t *testing.T) {
	var got Delivery
	h := DeliveryCheck("check-delivery", func(_ context.Context, _ Call, d Delivery) Result[DeliveryFacts] {
		got = d
		return OK(DeliveryFacts{Warnings: []string{"w"}}, "ok")
	})
	s := h.Schema()
	if s.Effect != hookv1.HookSchema_EFFECT_READ || !proto.Equal(s.Args, DeliverySchema()) {
		t.Errorf("schema %v", s)
	}
	var args structpb.Struct
	if err := protojson.Unmarshal([]byte(`{"apiVersion":"delivery.chalkos.dev/v1","phase":"apply","dryRun":false,
		"config":{"version":"v2","documents":[{"apiVersion":"a/v1","kind":"K","metadata":{"name":"n"},"spec":{"x":1}}]},
		"running":null,
		"materials":{"cluster":"lab","items":{"ca":{"type":"x509-ca","digest":"d","certificate":"PEM","withKey":true}}},
		"trust":{"cluster":"lab","replaced":false,"clusterCA":"PEM"},"nodeCertificate":false}`), &args); err != nil {
		t.Fatal(err)
	}
	resp, err := h.Run(t.Context(), Call{}, &args)
	if err != nil || resp.Result != hookv1.RunResponse_RESULT_OK || resp.Facts.Fields["warnings"].GetListValue().GetValues()[0].GetStringValue() != "w" {
		t.Fatalf("%v %v", resp, err)
	}
	if doc, ok := got.Config.Document("a/v1", "K", "n"); !ok || doc["spec"].(map[string]any)["x"] != 1.0 {
		t.Errorf("the document: %v %v", doc, ok)
	}
	if _, ok := got.Running.Document("a/v1", "K", "n"); ok {
		t.Error("a nil running config holds a document")
	}
	if m := got.Materials.Items["ca"]; m.Certificate != "PEM" || !m.WithKey || got.Trust.Cluster != "lab" {
		t.Errorf("the delivery %+v", got)
	}
}

// TestDeliverySchemaRefusesOtherFields checks that the schema is closed, so a check built against
// another version of the delivery fails its image's build rather than misreading a delivery.
func TestDeliverySchemaRefusesOtherFields(t *testing.T) {
	b, err := protojson.Marshal(DeliverySchema())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"additionalProperties":false`) {
		t.Errorf("the delivery schema is open: %s", b)
	}
}
