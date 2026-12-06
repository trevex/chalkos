package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/chalkos-dev/chalkos/test/fixtures/agent/sock"
)

// The status names the Manifests granted as credentials, the reloads and the facts output, and
// a hook reads it through the socket.
func TestStatusThroughTheSocket(t *testing.T) {
	dir := t.TempDir()
	creds := filepath.Join(dir, "credentials")
	if err := os.Mkdir(creds, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"document_Manifest.web.json", "document_Manifest.db.json", "material_node.cert.pem"} {
		if err := os.WriteFile(filepath.Join(creds, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	facts := filepath.Join(dir, "facts.json")
	if err := os.WriteFile(facts, []byte(`{"image":"test"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &agent{credentials: creds, facts: facts, node: "n1"}
	a.reloads.Add(2)

	path := filepath.Join(dir, "agent.sock")
	ln, err := listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			_ = sock.Serve(conn, a.handle)
		}
	}()
	var got sock.Status
	if err := sock.Ask(context.Background(), path, sock.Request{Op: sock.OpStatus}, &got); err != nil {
		t.Fatal(err)
	}
	want := sock.Status{Node: "n1", Reloads: 2, Manifests: []string{"db", "web"}, Facts: map[string]any{"image": "test"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("status = %+v, want %+v", got, want)
	}
}

// An unknown operation is an error the hook gets.
func TestUnknownOperation(t *testing.T) {
	a := &agent{}
	if _, err := a.handle(sock.Request{Op: "nap"}); err == nil {
		t.Error("an unknown operation was answered")
	}
}

// The certificate is written once, and kept across restarts.
func TestSelfSignedKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "agent.crt")
	if err := selfSigned(path); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := selfSigned(path); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(path); string(again) != string(first) {
		t.Error("the certificate was written again")
	}
}
