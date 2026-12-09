package orchestration

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/materials"
)

// membersFacts are what acmedb's members hook gives.
type membersFacts struct {
	Members []struct {
		Name  string `json:"name"`
		Voter bool   `json:"voter"`
	} `json:"members"`
}

type rebalanceArgs struct {
	MaxMoves int64 `json:"maxMoves"`
}

// operationHandlers are acmedb's hooks with those its operations call.
func operationHandlers() map[string]hook.Handler {
	hs := acmeHandlers()
	hs["members"] = read[hook.None, membersFacts]("members")
	hs["rebalance"] = write[rebalanceArgs, hook.None]("rebalance")
	return hs
}

// operationsJSON is acmedb's commands and operations, as a descriptor holds them.
const operationsJSON = `{
  "commands": {"names": ["acmedb", "adb"]},
  "operations": {
    "members": {
      "help": "List the members",
      "steps": [{"hook": "members", "on": {"anyOf": "role.voter"}, "output": {"name": "members", "type": "table"}}]
    },
    "rebalance": {
      "help": "Move shards",
      "args": {"type": "object", "properties": {"maxMoves": {"type": "integer", "default": 10}}},
      "steps": [{"hook": "rebalance", "on": {"anyOf": "role.leader"}, "args": {"maxMoves": "args.maxMoves"}}]
    },
    "credential": {
      "help": "Write a client credential",
      "derivesFrom": ["ca"],
      "args": {"type": "object", "properties": {
        "user": {"type": "string", "default": "admin"},
        "groups": {"type": "array", "items": {"type": "string"}, "default": ["ops"]},
        "validity": {"type": "string", "format": "duration", "default": "8h"}
      }},
      "steps": [
        {"name": "credential", "engine": "issue", "issue": {"from": "ca", "usages": ["client"],
          "subject": {"commonName": "args.user", "organizations": "args.groups"}, "validity": "args.validity"}},
        {"engine": "render", "render": {"template": "server: {{.endpoint}}\nca: {{.ca}}\ncert: {{.credential.cert}}\n",
          "values": {"endpoint": "endpoints.api.urls.https", "ca": "materials.ca.cert", "credential": "steps.credential"}},
          "output": {"name": "kubeconfig", "type": "credential", "file": {"default": "kubeconfig", "mode": "0600"}}}
      ]
    }
  }
}`

// operationsDescriptor is the valid descriptor with acmedb's operations.
func operationsDescriptor(t *testing.T) *Descriptor {
	t.Helper()
	d := validDescriptor(t)
	if err := json.Unmarshal([]byte(operationsJSON), d); err != nil {
		t.Fatal(err)
	}
	return d
}

// acmeDeclarations declare the x509-ca ca and the signing key sa.
var acmeDeclarations = &materials.Declarations{Materials: map[string]materials.Material{
	"ca": {Type: materials.X509CA},
	"sa": {Type: materials.SigningKey},
}}

func TestDecodeOperations(t *testing.T) {
	data, err := json.Marshal(operationsDescriptor(t))
	if err != nil {
		t.Fatal(err)
	}
	d, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Commands.Names; len(got) != 2 || got[0] != "acmedb" || got[1] != "adb" {
		t.Errorf("commands %v", got)
	}
	cred := d.Operations["credential"]
	if len(cred.Steps) != 2 || cred.Steps[0].Issue.From != "ca" || cred.Steps[1].Key() != "render" || cred.Steps[1].Output.File.Mode != "0600" {
		t.Errorf("credential %+v", cred)
	}
	if d.Operations["members"].Steps[0].On.AnyOf != "role.voter" || d.Operations["members"].Steps[0].Output.Type != OutputTable {
		t.Errorf("members %+v", d.Operations["members"])
	}
	names, err := ArgNames(cred)
	if err != nil || strings.Join(names, " ") != "groups user validity" {
		t.Errorf("args %v, %v", names, err)
	}
}

func TestCheckOperations(t *testing.T) {
	const cred = "chalkos.orchestration.operations.credential.steps"
	for name, tc := range map[string]struct {
		edit  func(d *Descriptor)
		decl  *materials.Declarations
		wants []string
	}{
		"valid": {func(*Descriptor) {}, acmeDeclarations, nil},
		"core command": {func(d *Descriptor) { d.Commands.Names[0] = "status" }, acmeDeclarations,
			[]string{`chalkos.orchestration.commands.names[0]: "status" is a chalkctl command; name the flavor's commands otherwise`}},
		"command name": {func(d *Descriptor) { d.Commands.Names[1] = "Adb" }, acmeDeclarations,
			[]string{`chalkos.orchestration.commands.names[1]: "Adb" is no lower-case word, such as acmedb or adb`}},
		"operations without commands": {func(d *Descriptor) { d.Commands = nil }, acmeDeclarations,
			[]string{"chalkos.orchestration.operations: operations need commands.names, the chalkctl command they run under"}},
		"no hook and no engine": {func(d *Descriptor) {
			d.Operations["members"].Steps[0] = OpStep{Name: "x"}
		}, acmeDeclarations, []string{"chalkos.orchestration.operations.members.steps[0]: a step calls a hook or the engine (issue or render)"}},
		"hook and engine": {func(d *Descriptor) {
			d.Operations["members"].Steps[0].Engine = EngineRender
		}, acmeDeclarations, []string{"chalkos.orchestration.operations.members.steps[0]: a step calls a hook or the engine, not both"}},
		"unknown engine": {func(d *Descriptor) {
			d.Operations["credential"].Steps[1].Engine = "mint"
		}, acmeDeclarations, []string{cred + `[1].engine: "mint"; it is issue or render`}},
		"target": {func(d *Descriptor) {
			d.Operations["members"].Steps[0].On = On{Target: true}
		}, acmeDeclarations, []string{"chalkos.orchestration.operations.members.steps[0].on: an operation has no target; use on.anyOf or on.each"}},
		"write hook": {func(d *Descriptor) {
			op := d.Operations["rebalance"]
			op.CLI = true
			d.Operations["rebalance"] = op
		}, acmeDeclarations, nil},
		"issue from an unknown material": {func(d *Descriptor) {
			d.Operations["credential"].Steps[0].Issue.From = "kubeconfigCA"
		}, acmeDeclarations, []string{cred + `[0].issue.from: "kubeconfigCA" is not in derivesFrom`, cred + "[0].issue.from: kubeconfigCA is no x509-ca material of the image's secrets.json"}},
		"issue from a signing key": {func(d *Descriptor) {
			d.Operations["credential"].Steps[0].Issue.From = "sa"
		}, acmeDeclarations, []string{cred + `[0].issue.from: "sa" is not in derivesFrom`, cred + "[0].issue.from: sa is no x509-ca material of the image's secrets.json"}},
		"issue without declarations": {func(*Descriptor) {}, nil,
			[]string{`chalkos.orchestration.operations.credential.derivesFrom[0]: "ca" is no x509-ca or signing-key material of the image`, cred + "[0].issue.from: ca is no x509-ca material of the image's secrets.json"}},
		"output type": {func(d *Descriptor) {
			d.Operations["members"].Steps[0].Output.Type = "yaml"
		}, acmeDeclarations, []string{`chalkos.orchestration.operations.members.steps[0].output.type: "yaml"; it is credential, table, text or json`}},
		"credential without a file": {func(d *Descriptor) {
			d.Operations["credential"].Steps[1].Output.File = nil
		}, acmeDeclarations, []string{cred + "[1].output: a credential is written to a file only; give it file"}},
		"output named as an argument": {func(d *Descriptor) {
			d.Operations["credential"].Steps[1].Output.Name = "user"
		}, acmeDeclarations, []string{cred + "[1].output.name: user names an argument too; the output's --user would be both"}},
		"reserved argument": {func(d *Descriptor) {
			op := d.Operations["rebalance"]
			op.Args = json.RawMessage(`{"type": "object", "properties": {"timeout": {"type": "string"}}}`)
			op.Steps[0].Args = map[string]string{"maxMoves": "1"}
			d.Operations["rebalance"] = op
		}, acmeDeclarations, []string{"chalkos.orchestration.operations.rebalance.args.timeout: chalkctl gives every operation --timeout; name the argument otherwise"}},
		"argument type": {func(d *Descriptor) {
			op := d.Operations["rebalance"]
			op.Args = json.RawMessage(`{"type": "object", "properties": {"maxMoves": {"type": "object"}}}`)
			d.Operations["rebalance"] = op
		}, acmeDeclarations, []string{`chalkos.orchestration.operations.rebalance.args: maxMoves is of type "object"; an argument is a string, boolean, integer or array of strings`}},
		"argument name": {func(d *Descriptor) {
			op := d.Operations["rebalance"]
			op.Args = json.RawMessage(`{"type": "object", "properties": {"max-moves": {"type": "integer"}}}`)
			op.Steps[0].Args = map[string]string{"maxMoves": "1"}
			d.Operations["rebalance"] = op
		}, acmeDeclarations, []string{`chalkos.orchestration.operations.rebalance.args: "max-moves" is no name in camel case, such as maxMoves`}},
		"CEL type of a subject": {func(d *Descriptor) {
			d.Operations["credential"].Steps[0].Issue.Subject.CommonName = "args.groups"
		}, acmeDeclarations, []string{cred + "[0].issue.subject.commonName: gives list(string); it must give string"}},
		"unknown argument": {func(d *Descriptor) {
			d.Operations["credential"].Steps[0].Issue.Subject.CommonName = "args.name"
		}, acmeDeclarations, []string{cred + "[0].issue.subject.commonName: ERROR: <input>:1:5: undefined field 'name'"}},
		"later step": {func(d *Descriptor) {
			d.Operations["credential"].Steps[0].Issue.Subject.CommonName = "steps.render"
		}, acmeDeclarations, []string{cred + "[0].issue.subject.commonName: steps.render is a later step"}},
		"no such step": {func(d *Descriptor) {
			d.Operations["credential"].Steps[1].Render.Values["x"] = "steps.mint"
		}, acmeDeclarations, []string{cred + "[1].render.values.x: no step mint in the operation"}},
		"hook argument type": {func(d *Descriptor) {
			d.Operations["rebalance"].Steps[0].Args["maxMoves"] = "'ten'"
		}, acmeDeclarations, []string{"chalkos.orchestration.operations.rebalance.steps[0].args.maxMoves: gives string; hook rebalance takes integer"}},
		"on reads the node": {func(d *Descriptor) {
			d.Operations["members"].Steps[0].On = On{Each: "node.name != '' && node.config.documents.size() >= 0"}
		}, acmeDeclarations, nil},
		"reserved output without a file": {func(d *Descriptor) {
			d.Operations["members"].Steps[0].Output.Name = "timeout"
		}, acmeDeclarations, []string{"chalkos.orchestration.operations.members.steps[0].output.name: chalkctl gives every operation --timeout; name the output otherwise"}},
		"issue output not a credential": {func(d *Descriptor) {
			d.Operations["credential"].Steps[0].Output = &Output{Name: "cert", Type: OutputText}
		}, acmeDeclarations, []string{cred + `[0].output.type: "text"; it is credential, as the step gives the leaf it issues`}},
		"render of an issued leaf not a credential": {func(d *Descriptor) {
			d.Operations["credential"].Steps[1].Output.Type = OutputText
		}, acmeDeclarations, []string{cred + `[1].output.type: "text"; it is credential, as the step gives the credential of step credential`}},
		"render of a render of an issued leaf not a credential": {func(d *Descriptor) {
			op := d.Operations["credential"]
			op.Steps[1].Output = nil
			op.Steps = append(op.Steps, OpStep{Name: "copy", Engine: EngineRender, Render: &Render{Template: "{{.x}}", Values: map[string]string{"x": "steps.render"}},
				Output: &Output{Name: "copy", Type: OutputText}})
			d.Operations["credential"] = op
		}, acmeDeclarations, []string{cred + `[2].output.type: "text"; it is credential, as the step gives the credential of step render`}},
		"steps by a computed name": {func(d *Descriptor) {
			d.Operations["credential"].Steps[1].Render.Values["x"] = "steps[args.user]"
		}, acmeDeclarations, []string{cred + "[1].render.values.x: steps is read by a step's name alone, as steps.<name>"}},
		"an argument the operation does not take": {func(d *Descriptor) {
			d.Operations["members"].Steps[0].On = On{AnyOf: "args.user == ''"}
		}, acmeDeclarations, []string{"chalkos.orchestration.operations.members.steps[0].on.anyOf: ERROR: <input>:1:5: undefined field 'user'"}},
		"template": {func(d *Descriptor) {
			d.Operations["credential"].Steps[1].Render.Template = "{{.ca"
		}, acmeDeclarations, []string{cred + "[1].render.template: template: render:1: unclosed action"}},
	} {
		t.Run(name, func(t *testing.T) { checkOperations(t, tc.edit, tc.decl, tc.wants) })
	}
}

// checkOperations checks acmedb's operations, edited, against decl: its problems are wants, each
// by its prefix, in order.
func checkOperations(t *testing.T, edit func(d *Descriptor), decl *materials.Declarations, wants []string) {
	t.Helper()
	d := operationsDescriptor(t)
	edit(d)
	table, err := hook.ParseTable(tableOf(t, operationHandlers()))
	if err != nil {
		t.Fatal(err)
	}
	got := Check(&Bundle{Descriptor: d, Hooks: table}, decl)
	if len(got) != len(wants) {
		t.Fatalf("got %q, want %q", got, wants)
	}
	for i, want := range wants {
		if !strings.HasPrefix(string(got[i]), want) {
			t.Errorf("problem %d: got %q, want %q", i, got[i], want)
		}
	}
}

// derivesFrom names x509-ca or signing-key materials of the image, lists every material an issue
// step issues from and every materials.<name> an expression reads, and goes with no hook that
// writes.
func TestDerivesFromChecks(t *testing.T) {
	const op = "chalkos.orchestration.operations."
	decl := &materials.Declarations{Materials: map[string]materials.Material{
		"ca":      {Type: materials.X509CA},
		"proxyCA": {Type: materials.X509CA},
		"sa":      {Type: materials.SigningKey},
		"key":     {Type: materials.NamedSymmetricKey},
	}}
	derives := func(name string, from ...string) func(d *Descriptor) {
		return func(d *Descriptor) {
			o := d.Operations[name]
			o.DerivesFrom = from
			d.Operations[name] = o
		}
	}
	trust := func(expr string, from ...string) func(d *Descriptor) {
		return func(d *Descriptor) {
			d.Operations["trust"] = Operation{Help: "Write the trusted CAs", DerivesFrom: from, Steps: []OpStep{{
				Engine: EngineRender, Render: &Render{Template: "{{.t}}", Values: map[string]string{"t": expr}},
				Output: &Output{Name: "trust", Type: OutputText},
			}}}
		}
	}
	for name, tc := range map[string]struct {
		edit  func(d *Descriptor)
		wants []string
	}{
		"listed":           {func(*Descriptor) {}, nil},
		"more than read":   {derives("credential", "ca", "proxyCA", "sa"), nil},
		"a signing key":    {trust("materials.sa.publicKey", "sa"), nil},
		"read by an index": {trust("materials['proxyCA'].trust", "proxyCA"), nil},
		"no such material": {derives("credential", "ca", "kubeCA", "key"), []string{
			op + `credential.derivesFrom[1]: "kubeCA" is no x509-ca or signing-key material of the image`,
			op + `credential.derivesFrom[2]: "key" is no x509-ca or signing-key material of the image`,
		}},
		"issue from": {derives("credential", "proxyCA"), []string{
			op + `credential.steps[0].issue.from: "ca" is not in derivesFrom`,
			op + "credential.steps[1].render.values.ca: reads materials.ca, which derivesFrom does not list",
		}},
		"reads": {trust("materials.proxyCA.trust"), []string{
			op + "trust.steps[0].render.values.t: reads materials.proxyCA, which derivesFrom does not list",
		}},
		"read by a name alone": {trust("materials[cluster.name].trust", "proxyCA"), []string{
			op + "trust.steps[0].render.values.t: materials is read by a material's name alone, as materials.<name>",
		}},
		"writes": {derives("rebalance", "ca"), []string{
			op + "rebalance.derivesFrom: the operation calls rebalance, a hook that writes; an operation with derivesFrom is run again on its own and must only read",
		}},
	} {
		t.Run(name, func(t *testing.T) { checkOperations(t, tc.edit, decl, tc.wants) })
	}
}

// An operation's steps see args, typed from its schema, steps, materials, config, cluster,
// endpoints and flags; its on also node and role.
func TestOperationEnv(t *testing.T) {
	d := operationsDescriptor(t)
	d.Operations["members"].Steps[0].On = On{AnyOf: "role.voter && node.config.documents.size() >= 0"}
	table, err := hook.ParseTable(tableOf(t, operationHandlers()))
	if err != nil {
		t.Fatal(err)
	}
	c, err := Compile(&Bundle{Descriptor: d, Hooks: table})
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{
		"args":      map[string]any{"user": "alice", "groups": []any{"ops"}, "validity": "8h"},
		"steps":     map[string]any{"credential": map[string]any{"cert": "CERT"}},
		"materials": map[string]any{"ca": map[string]any{"cert": "CA", "publicKey": ""}},
		"config":    map[string]any{"documents": map[string]any{"Cluster": map[string]any{"spec": map[string]any{"name": "lab"}}}},
		"cluster":   map[string]any{"name": "lab"},
		"endpoints": map[string]any{"api": map[string]any{"host": "api.lab", "addresses": []any{}, "ports": []any{}, "urls": map[string]any{"https": "https://api.lab:6443"}}},
		"flags":     map[string]any{},
	}
	for expr, want := range map[string]any{
		"args.user + ':' + args.groups[0]":                        "alice:ops",
		"steps.credential.cert":                                   "CERT",
		"materials.ca.cert":                                       "CA",
		"config.documents.Cluster.spec.name + '/' + cluster.name": "lab/lab",
		"endpoints.api.urls.https":                                "https://api.lab:6443",
	} {
		got, err := c.EvalOp(PlaceOperation, "credential", expr, vars)
		if err != nil || got != want {
			t.Errorf("%s = %v, %v; want %v", expr, got, err, want)
		}
	}
	if _, err := c.EvalOp(PlaceOperation, "credential", "node.name", vars); err == nil || !strings.Contains(err.Error(), "undeclared reference to 'node'") {
		t.Errorf("node in an operation's step: %v", err)
	}
	vars["node"] = map[string]any{"name": "db-1", "image": map[string]any{}, "config": map[string]any{}, "desired": map[string]any{}, "status": map[string]any{"acmedb": map[string]any{}}}
	vars["role"] = map[string]any{"voter": true}
	if ok, err := c.BoolOp(PlaceOperationNode, "members", "role.voter && node.name == 'db-1'", vars); err != nil || !ok {
		t.Errorf("on over node and role: %v, %v", ok, err)
	}
	if c.ReadsConfig || c.ReadsDesiredConfig {
		t.Error("an operation's on over its declared node makes runs read nodes' config")
	}
	if _, err := Env(&Bundle{Descriptor: d, Hooks: table}, PlaceOperation); err == nil {
		t.Error("Env gives an operation's place without its operation")
	}
}

// A credential's file is 0600 unless its mode says otherwise; another output's 0644.
func TestOutputFileMode(t *testing.T) {
	for _, tc := range []struct {
		o    Output
		want uint32
	}{
		{Output{Type: OutputCredential, File: &OutputFile{Default: "k"}}, 0o600},
		{Output{Type: OutputText, File: &OutputFile{Default: "k"}}, 0o644},
		{Output{Type: OutputCredential, File: &OutputFile{Default: "k", Mode: "0640"}}, 0o640},
	} {
		if got, err := tc.o.FileMode(); err != nil || got != tc.want {
			t.Errorf("%+v: %o, %v; want %o", tc.o, got, err, tc.want)
		}
	}
}
