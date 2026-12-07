package deliver_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
)

func redacted(t *testing.T, yaml string) config.Redacted {
	t.Helper()
	docs, err := config.Parse(strings.NewReader(yaml))
	if err != nil {
		t.Fatal(err)
	}
	return config.Redact(docs)
}

// TestCompare compares a slot's documents with the fleet documents': its summary and its diff,
// a removed document named in both.
func TestCompare(t *testing.T) {
	node := redacted(t, "apiVersion: storage.chalkos.dev/v1alpha1\nkind: Volume\nmetadata: {name: old}\nspec: {mountPoint: /srv/old}\n")
	want := redacted(t, "apiVersion: storage.chalkos.dev/v1alpha1\nkind: Volume\nmetadata: {name: data}\nspec: {mountPoint: /srv/data}\n")
	c := deliver.Compare(node, want)
	if got := c.Summary(); got != `config 1 added, 1 removed (Volume "old"), 0 changed` {
		t.Errorf("Summary = %q", got)
	}
	var b bytes.Buffer
	c.Write(&b)
	if got := b.String(); got != "+ Volume \"data\"\n- Volume \"old\" (on the node, not in the fleet documents)\n" {
		t.Errorf("Write = %q", got)
	}
	if got := deliver.Compare(node, node).Summary(); got != "config unchanged" {
		t.Errorf("Summary of the same config = %q", got)
	}
}
