package flavor_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

type named string

func (n named) Name() string { return string(n) }

// filtering drops every document but those of its kind, and issues one payload per node.
type filtering struct {
	named
	kind string
}

func (f filtering) NodeDocuments(docs []config.Document) []config.Document {
	var kept []config.Document
	for _, d := range docs {
		if d.Kind == f.kind {
			kept = append(kept, d)
		}
	}
	return kept
}

func (f filtering) Payloads(_ clustersecrets.Secrets, _, node string, _ []config.Document, _ time.Time) ([]*anypb.Any, error) {
	a, err := anypb.New(wrapperspb.String(string(f.named) + "/" + node))
	return []*anypb.Any{a}, err
}

// Check refuses two flavors of one name.
func TestSetCheck(t *testing.T) {
	if err := (flavor.Set{named("a"), named("b")}).Check(); err != nil {
		t.Errorf("distinct names refused: %v", err)
	}
	err := (flavor.Set{named("a"), named("a")}).Check()
	if err == nil || !strings.Contains(err.Error(), "two flavors are called a") {
		t.Errorf("Check = %v", err)
	}
}

// facted carries its name as facts in the file facts/<name>, and claims facts of its name.
type facted struct{ named }

func (f facted) ContractFacts(read func(name string) ([]byte, error)) (*anypb.Any, error) {
	data, err := read("facts/" + string(f.named))
	if err != nil || data == nil {
		return nil, err
	}
	return anypb.New(wrapperspb.String(string(data)))
}

func (f facted) Target(facts *anypb.Any, t *config.Target) (bool, error) {
	var v wrapperspb.StringValue
	if err := facts.UnmarshalTo(&v); err != nil || v.Value != string(f.named) {
		return false, nil
	}
	t.Platform = v.Value
	return true, nil
}

// ContractFacts reads the facts of the one flavor whose file the image holds and refuses two;
// Target has the flavor that claims them add its translation.
func TestSetFacts(t *testing.T) {
	s := flavor.Set{named("plain"), facted{"k"}, facted{"r"}}
	files := map[string][]byte{"facts/k": []byte("k")}
	read := func(name string) ([]byte, error) { return files[name], nil }
	facts, err := s.ContractFacts(read)
	if err != nil || facts == nil {
		t.Fatalf("ContractFacts = %v, %v", facts, err)
	}
	var target config.Target
	if claimed, err := s.Target(facts, &target); !claimed || err != nil || target.Platform != "k" {
		t.Errorf("Target = %v, %v, %+v", claimed, err, target)
	}
	if claimed, err := (flavor.Set{facted{"r"}}).Target(facts, &target); claimed || err != nil {
		t.Errorf("Target of facts no flavor claims = %v, %v", claimed, err)
	}
	files["facts/r"] = []byte("r")
	if _, err := s.ContractFacts(read); err == nil || !strings.Contains(err.Error(), "facts of the k and r flavors") {
		t.Errorf("ContractFacts of two flavors = %v", err)
	}
}

// A revocation's time reads as since when, or as unknown for the zero time.
func TestRevokedSince(t *testing.T) {
	at := time.Date(2026, 12, 2, 10, 41, 7, 0, time.FixedZone("CET", 3600))
	if got := flavor.RevokedSince(at); got != "since 2026-12-02T09:41:07Z" {
		t.Errorf("RevokedSince = %q", got)
	}
	if got := flavor.RevokedSince(time.Time{}); got != "at an unknown time" {
		t.Errorf("RevokedSince(zero) = %q", got)
	}
	err := &flavor.RevokedError{Node: "w1", Since: at, Does: "config apply delivers it a share"}
	if want := "w1 is revoked since 2026-12-02T09:41:07Z, and config apply delivers it a share only once it is unrevoked"; err.Error() != want {
		t.Errorf("RevokedError = %q", err)
	}
}

// NotRefreshedError names the revocations not refreshed with why, and the nodes whose list is
// unknown with the error of the read, when there is one.
func TestNotRefreshedError(t *testing.T) {
	err := &flavor.NotRefreshedError{
		Failed:     []flavor.RefreshFailure{{Node: "w1", Err: errors.New("cp1 refused")}, {Node: "w2", Err: errors.New("cp1 is down")}},
		Unknown:    []string{"w3"},
		UnknownErr: errors.New("no control plane answers"),
	}
	want := "no control plane answers; whether [w3] are revoked is unknown, so their revocations were not refreshed\n" +
		"the revocations of [w1 w2] were not refreshed ([cp1 refused cp1 is down])"
	if err.Error() != want {
		t.Errorf("Error = %q", err)
	}
	if got := (&flavor.NotRefreshedError{Unknown: []string{"w3"}}).Error(); strings.Contains(got, "<nil>") || !strings.HasPrefix(got, "whether [w3]") {
		t.Errorf("without UnknownErr: %q", got)
	}
}

// NodeDocuments runs every flavor's filter in order; Payloads collects every flavor's payloads;
// Hooks finds the flavors with a part.
func TestSetDocumentsAndPayloads(t *testing.T) {
	docs := []config.Document{{Kind: "Node"}, {Kind: "Addon"}}
	s := flavor.Set{named("plain"), filtering{named("k"), "Node"}}
	if got := s.NodeDocuments(docs); len(got) != 1 || got[0].Kind != "Node" {
		t.Errorf("NodeDocuments = %v", got)
	}
	payloads, err := s.Payloads(clustersecrets.Secrets{}, "lab", "w1", docs, time.Now())
	if err != nil || len(payloads) != 1 {
		t.Fatalf("Payloads = %v, %v", payloads, err)
	}
	if got := flavor.Hooks[flavor.Documents](s); len(got) != 1 {
		t.Errorf("Hooks[Documents] = %v", got)
	}
}

// Expiring reports whether an expiry's window has begun at now, as chalkd does: not yet at
// WarnAt itself.
func TestExpiring(t *testing.T) {
	now := time.Now()
	e := flavor.Expiry{NotAfter: now.Add(48 * time.Hour), WarnAt: now.Add(24 * time.Hour)}
	if e.Expiring(now) || e.Expiring(e.WarnAt) || !e.Expiring(now.Add(25*time.Hour)) {
		t.Error("Expiring does not follow WarnAt")
	}
}

// ViaFirst moves on past the nodes whose error next accepts, names the node of an error it stops
// at, and says that none answered when every one failed.
func TestViaFirst(t *testing.T) {
	down := connect.NewError(connect.CodeUnavailable, "down")
	answers := map[string]error{"a": down, "b": nil, "c": errors.New("refused")}
	call := func(_ context.Context, name string, fn func(*client.Conn) error) error {
		if err := answers[name]; err != nil {
			return err
		}
		return fn(nil)
	}
	next := func(err error) bool { return connect.CodeOf(err) == connect.CodeUnavailable }
	ok := func(*client.Conn) error { return nil }
	ctx := context.Background()
	if got, err := flavor.ViaFirst(ctx, call, []string{"a", "b"}, next, ok); got != "b" || err != nil {
		t.Errorf("a down, b answers: %q, %v", got, err)
	}
	if _, err := flavor.ViaFirst(ctx, call, []string{"c", "b"}, next, ok); err == nil || err.Error() != "c: refused" {
		t.Errorf("c refuses: %v", err)
	}
	if _, err := flavor.ViaFirst(ctx, call, []string{"a"}, next, ok); err == nil || !strings.HasPrefix(err.Error(), "none of a answered: a: ") {
		t.Errorf("a down alone: %v", err)
	}
	if _, err := flavor.ViaFirst(ctx, call, nil, next, ok); err == nil {
		t.Error("no names answers")
	}
}
