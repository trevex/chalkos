package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/outputs"
	"github.com/trevex/chalkos/pkg/schema"
)

func TestWriteBuiltins(t *testing.T) {
	page := filepath.Join(t.TempDir(), "builtins.md")
	if err := writeBuiltins(page, "testdata/builtins/plain"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.HasPrefix(got, "---\ntitle: \"Built-ins\"\n") {
		t.Errorf("front matter: %q", got[:min(len(got), 80)])
	}
	order := []string{
		"\n# Built-ins\n\nThis page is for ",
		"\n## Change rules { #change-rules }\n\n",
		"\n### Volume { #rules-volume }\n\n",
		"\n## Facts { #facts }\n\n",
		"| `disks`{ #fact-disks } |",
		"\n## Validators { #validators }\n\n",
		"| `demo`{ #validator-demo } |",
		"\n## Outputs { #outputs }\n\n",
		"| `chrony`{ #output-chrony } |",
		"\n## Effects { #effects }\n\n",
		"| `chrony`{ #effect-chrony } |",
		"\n## Diagnostics { #diagnostics }\n\n",
		"| `ping`{ #diagnostic-ping } |",
		"\nSources: ",
	}
	last := -1
	for _, h := range order {
		i := strings.Index(got, h)
		if i <= last {
			t.Errorf("%q at %d, after %d", h, i, last)
		}
		last = i
	}
	for _, want := range []string{
		// A kind rule comes first, then the field rules by path, also those of a $ref, each with
		// what it guards, or — without a description. A long expression follows the table; a pipe
		// outside a code span is escaped, a span with a pipe is a code element, and a placeholder
		// is escaped.
		"| Rule | Field | Guards | Takes | Expression | Message |\n| --- | --- | --- | --- | --- | --- |\n" +
			"| 1 | — | A volume keeps its recorded size, and its disk is plugged in. | `reset` | after the table | after the table |\n" +
			"| 2 | `spec.size` | A volume keeps its size, &lt;size>. | `refuse` | <code>self &#61;&#61; oldSelf &#124;&#124; facts&#46;recorded &#61;&#61; null</code> | the size \\| stays |\n" +
			"| 3 | `spec.taint.key` | — | `refuse` | `self != ''` | a key |\n",
		"\nExpression of rule 1:\n\n```text\nfacts.recorded == null || documents.all(n, documents[n].spec.size == facts.recorded.volumes[n].size && facts.disks[n].present)\n```\n",
		"\nMessage of rule 1:\n\n```text\ndocuments.filter(n, true)\n  .join(\"; \")\n```\n",
		// Store paths show as the names of their programs and files.
		"| Fact | Reads | Read by |\n| --- | --- | --- |\n" +
			"| `disks`{ #fact-disks } | What `chalkos-storage-facts disks` prints. | The rules of `Volume`. |\n" +
			"| `fallback`{ #fact-fallback } | What `chalkos-storage-facts fallback` prints, given the fallback secret. | — |\n" +
			"| `peer`{ #fact-peer } | File `/run/chalkos/demo/peer.json`. | The effects `chalkd-peer` and `demo`. |\n" +
			"| `recorded`{ #fact-recorded } | File `/state/storage/storage.json`. | The rules of `Volume`. |\n" +
			"| `share`{ #fact-share } | The key `kind` of the file `/state/demo/share.json`, and the SHA-256 of each other key. | The effects `chalkd-share` and `demo`. |\n",
		"| Output | Inputs | Directory | Renderer | Check |\n| --- | --- | --- | --- | --- |\n" +
			"| `chrony`{ #output-chrony } | `TimeSync` | `/run/chalkos/outputs/chrony` | Go template `servers.sources.tmpl` | yes |\n" +
			"| `hosts`{ #output-hosts } | `Host` | `/run/chalkos/outputs/hosts` | The documents of `Host` and `Volume` | no |\n" +
			"| `labels`{ #output-labels } | `Host` | `/run/chalkos/outputs/labels` | jq program `labels.conf.jq` | no |\n" +
			"| `networkd`{ #output-networkd } | `Link`, `NetDev`, `Network` | `/run/systemd/network` | Command `chalkos-render networkd chalkos-networkd-schemas` | no |\n",
		"| Effect | Fires when | Does |\n| --- | --- | --- |\n" +
			"| `chalkd-peer`{ #effect-chalkd-peer } | `facts.peer != oldFacts.peer` holds. | Runs chalkd's action `image:restart`. |\n" +
			"| `chalkd-share`{ #effect-chalkd-share } | `facts.share != oldFacts.share` holds. | Runs chalkd's action `image:reload`. |\n" +
			"| `chrony`{ #effect-chrony } | The output `chrony` changed. | Runs `chalkos-chrony-reload-sources`. |\n" +
			"| `demo`{ #effect-demo } | The documents of `Host`, or a value of a Secret they reference, changed, or the `when` after the table holds, which reads the documents of `Volume` and the facts `peer` and `share`. | Restarts `demo.service` and `demo-agent.service`, and starts them when they are stopped. |\n" +
			"| `networkd`{ #effect-networkd } | The output `networkd` changed. | Reloads `systemd-networkd.service`. |\n",
		"\n`when` of `demo`:\n\n```text\ncel.bind(d, config[\"storage.chalkos.dev/v1alpha1\"].Volume, d)",
		// A diagnostic's command shows without store paths, and a script of several lines follows
		// the table; its parameters list the required ones first, each with its range, values or
		// pattern and its default.
		"| Diagnostic | Does | Parameters | Role | Capabilities |\n| --- | --- | --- | --- | --- |\n" +
			"| `ping`{ #diagnostic-ping } | Sends ICMP echo requests to an address. Runs `ping -n -w 10 -c {count} {address}`. | `address`, address; `count`, int from 1 to 10, default `4` | operator | `CAP_NET_RAW` |\n" +
			"| `route-get`{ #diagnostic-route-get } | The route the kernel takes to an address. Runs `ip -json route get {address}`. | `address`, address | reader | — |\n" +
			"| `routes`{ #diagnostic-routes } | The routes of one family in one table. Runs `ip -json -family {family} route show table {table}`. | `family`, enum of `inet` or `inet6`, default `inet`; `table`, pattern <code>&#94;&#40;main&#124;local&#124;default&#124;all&#124;&#91;0&#45;9&#93;&#43;&#41;&#36;</code>, default `main` | reader | — |\n" +
			"| `tcp-connect`{ #diagnostic-tcp-connect } | Opens a TCP connection to an address and port. Runs `bash -c <script> tcp-connect {address} {port}`, with the script after the table. | `address`, address; `port`, int from 1 to 65535 | operator | — |\n" +
			"\nScript of `tcp-connect`:\n\n```text\nif : <>\"/dev/tcp/$1/$2\"; then\n  echo \"connected to $1 port $2\"\nfi\n```\n",
		// A validator's command is its program, without its store path, with validate and its name.
		"| Validator | Inputs | Command |\n| --- | --- | --- |\n" +
			"| `demo`{ #validator-demo } | `Host`, `Volume` | `chalkos-render validate demo` |\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the page lacks:\n%s", want)
		}
	}
	if strings.Contains(got, "/nix/store") {
		t.Errorf("the page shows a store path:\n%s", got)
	}
	if strings.Contains(got, "#rules-host") {
		t.Errorf("the page has a section for a kind without rules:\n%s", got)
	}
}

// A sort of built-in the image declares none of reads None.
func TestWritePartWithoutBuiltins(t *testing.T) {
	var b strings.Builder
	writePart(&b, "validator", "Validators", "intro\n", builtinImage{}, writeValidators, map[string]outputs.Validator{})
	if want := "\n## Validators { #validators }\n\nintro\n\nNone.\n"; b.String() != want {
		t.Errorf("section %q, want %q", b.String(), want)
	}
}

// A kind whose name two groups share takes its group in the anchor of its rules.
func TestWriteRulesAnchorsASharedName(t *testing.T) {
	var b strings.Builder
	kind := schema.Kind{APIVersion: "demo.example.org/v1alpha1", Kind: "Volume"}
	rules := []kindRules{{kind, []builtinRule{{Rule: schema.Rule{Rule: "self == oldSelf"}, field: "spec.size"}}}}
	writeRules(&b, rules, map[string]bool{"Volume": true})
	if !strings.Contains(b.String(), "### Volume { #rules-volume-demo }") {
		t.Errorf("section:\n%s\nlacks the rules of Volume by its group", b.String())
	}
}
