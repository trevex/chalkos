package orchestration

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/chalkos-dev/chalkos/pkg/hook"
)

// The acmedb flavor's hooks, as spec examples write them.
type (
	acmeFacts struct {
		Member bool `json:"member"`
		Leader bool `json:"leader"`
	}
	quorumArgs struct {
		Excluding string `json:"excluding"`
	}
	transferArgs struct {
		Away string `json:"away"`
	}
	replicationFacts struct {
		Voters []struct {
			LagBytes int64 `json:"lagBytes"`
		} `json:"voters"`
		Leader string `json:"leader"`
	}
)

func read[A, F any](name string, opts ...hook.Option) hook.Handler {
	return hook.Read(name, func(context.Context, hook.Call, A) hook.Result[F] {
		var f F
		return hook.OK(f, "")
	}, opts...)
}

func write[A, F any](name string, opts ...hook.Option) hook.Handler {
	return hook.Write(name, func(context.Context, hook.Call, A) hook.Result[F] {
		var f F
		return hook.OK(f, "")
	}, opts...)
}

// acmeHandlers are the hooks of acmedb's program, by name.
func acmeHandlers() map[string]hook.Handler {
	hs := map[string]hook.Handler{}
	for _, h := range []hook.Handler{
		read[hook.None, acmeFacts]("facts"),
		read[quorumArgs, hook.None]("quorum"),
		write[transferArgs, hook.None]("leader-transfer"),
		read[hook.None, hook.None]("caught-up", hook.Reasons("LAGGING")),
		read[hook.None, hook.None]("local-ready"),
		read[hook.None, replicationFacts]("replication"),
	} {
		hs[h.Name()] = h
	}
	return hs
}

// tableOf is the hooks.json of the handlers, as acmedb's program, each of the operator role.
func tableOf(t *testing.T, hs map[string]hook.Handler) []byte {
	t.Helper()
	return tableOfRoles(t, hs, nil)
}

// tableOfRoles is the hooks.json of the handlers with the roles roles gives by name, operator for
// the others.
func tableOfRoles(t *testing.T, hs map[string]hook.Handler, roles map[string]string) []byte {
	t.Helper()
	entries := map[string]any{}
	for name, h := range hs {
		s, err := protojson.Marshal(h.Schema())
		if err != nil {
			t.Fatal(err)
		}
		role := roles[name]
		if role == "" {
			role = hook.RoleOperator
		}
		entries[name] = map[string]any{"program": []string{"/nix/store/aaaa-acmedb-hooks/bin/acmedb-hooks"}, "role": role, "schema": json.RawMessage(s)}
	}
	data, err := json.Marshal(map[string]any{"apiVersion": hook.TableAPIVersion, "flavor": "acmedb", "hooks": entries})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func descriptorJSON(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/orchestration.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}
