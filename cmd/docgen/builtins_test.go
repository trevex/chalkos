package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/diagnostics"
	"github.com/trevex/chalkos/pkg/facts"
	"github.com/trevex/chalkos/pkg/schema"
)

func TestWriteBuiltins(t *testing.T) {
	page := filepath.Join(t.TempDir(), "builtins.md")
	if err := writeBuiltins(page, "testdata/builtins/default", "testdata/builtins/plain", "testdata/builtins/router"); err != nil {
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
	// Each section has the built-ins of every image, those of the image without Kubernetes, then
	// those only the default image has, and those only the router image has.
	order := []string{
		"\n# Built-ins\n\nThis page is for ",
		"\n## Change rules { #change-rules }\n\n",
		"\n### Every image { #rules-every-image }\n\n",
		"\n#### Volume { #rules-volume }\n\n",
		"\n### Images with Kubernetes { #rules-kubernetes }\n\n",
		"\n#### Node { #rules-node }\n\n",
		"\n### Router images { #rules-router-images }\n\n",
		"\n#### FirewallZone { #rules-firewallzone }\n\n",
		"\n## Facts { #facts }\n\n",
		"\n### Every image { #facts-every-image }\n\n",
		"| `disks`{ #fact-disks } |",
		"\n### Images with Kubernetes { #facts-kubernetes }\n\n",
		"| `share`{ #fact-share } |",
		"\n### Router images { #facts-router-images }\n\nNone.\n",
		"\n## Validators { #validators }\n\n",
		"\n### Every image { #validators-every-image }\n\nNone.\n",
		"\n### Images with Kubernetes { #validators-kubernetes }\n\nNone.\n",
		"\n### Router images { #validators-router-images }\n\n",
		"| `router`{ #validator-router } |",
		"\n## Outputs { #outputs }\n\n",
		"\n### Every image { #outputs-every-image }\n\n",
		"| `chrony`{ #output-chrony } |",
		"\n### Images with Kubernetes { #outputs-kubernetes }\n\n",
		"| `kubelet`{ #output-kubelet } |",
		"\n### Router images { #outputs-router-images }\n\n",
		"| `router-nftables`{ #output-router-nftables } |",
		"\n## Effects { #effects }\n\n",
		"\n### Every image { #effects-every-image }\n\n",
		"| `chrony`{ #effect-chrony } |",
		"\n### Images with Kubernetes { #effects-kubernetes }\n\n",
		"| `kubernetes`{ #effect-kubernetes } |",
		"\n### Router images { #effects-router-images }\n\n",
		"| `router-nftables`{ #effect-router-nftables } |",
		"\n## Diagnostics { #diagnostics }\n\n",
		"\n### Every image { #diagnostics-every-image }\n\n",
		"| `ping`{ #diagnostic-ping } |",
		"\n### Images with Kubernetes { #diagnostics-kubernetes }\n\n",
		"| `crictl-pods`{ #diagnostic-crictl-pods } |",
		"\n### Router images { #diagnostics-router-images }\n\n",
		"| `traceroute`{ #diagnostic-traceroute } |",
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
		"| 1 | — | The node keeps the type of its share. | `refuse` | <code>facts&#46;share &#61;&#61; null &#124;&#124; documents&#46;all&#40;n&#44; documents&#91;n&#93;&#46;spec&#46;type &#61;&#61; facts&#46;share&#46;kind&#41;</code> | `\"the type is \" + facts.share.kind` |\n" +
			"| 2 | `spec.labels` | — | `refuse` | <code>facts&#46;share &#61;&#61; null &#124;&#124; self &#61;&#61; oldSelf</code> | the labels are fixed |\n",
		// Store paths show as the names of their programs and files.
		"| Fact | Reads | Read by |\n| --- | --- | --- |\n" +
			"| `disks`{ #fact-disks } | What `chalkos-storage-facts disks` prints. | The rules of `Volume`. |\n" +
			"| `fallback`{ #fact-fallback } | What `chalkos-storage-facts fallback` prints, given the fallback secret. | — |\n" +
			"| `recorded`{ #fact-recorded } | File `/state/storage/storage.json`. | The rules of `Volume`. |\n",
		"| `cluster`{ #fact-cluster } | File `/run/chalkos/kubernetes/cluster.json`. | The effects `chalkd-cluster` and `kubernetes`. |\n" +
			"| `share`{ #fact-share } | The key `kind` of the file `/state/kubernetes/share.json`, and the SHA-256 of each other key. | The rules of `Node`, and the effects `chalkd-share` and `kubernetes`. |\n",
		"| Output | Inputs | Directory | Renderer | Check |\n| --- | --- | --- | --- | --- |\n" +
			"| `chrony`{ #output-chrony } | `TimeSync` | `/run/chalkos/outputs/chrony` | Go template `servers.sources.tmpl` | yes |\n" +
			"| `networkd`{ #output-networkd } | `Link`, `NetDev`, `Network` | `/run/systemd/network` | Command `chalkos-render networkd chalkos-networkd-schemas` | no |\n",
		"| `kubelet`{ #output-kubelet } | `Node` | `/run/chalkos/outputs/kubelet` | The documents of `Node` and `Cluster` | no |\n" +
			"| `labels`{ #output-labels } | `Node` | `/run/chalkos/outputs/labels` | jq program `labels.conf.jq` | no |\n",
		"| Effect | Fires when | Does |\n| --- | --- | --- |\n" +
			"| `chrony`{ #effect-chrony } | The output `chrony` changed. | Runs `chalkos-chrony-reload-sources`. |\n" +
			"| `networkd`{ #effect-networkd } | The output `networkd` changed. | Reloads `systemd-networkd.service`. |\n",
		"| `chalkd-cluster`{ #effect-chalkd-cluster } | `facts.cluster != oldFacts.cluster` holds. | Runs chalkd's action `kubernetes:restart`. |\n" +
			"| `chalkd-share`{ #effect-chalkd-share } | `facts.share != oldFacts.share` holds. | Runs chalkd's action `kubernetes:reload`. |\n" +
			"| `kubernetes`{ #effect-kubernetes } | The documents of `Host`, or a value of a Secret they reference, changed, or the `when` after the table holds, which reads the documents of `Node` and the facts `cluster` and `share`. | Restarts `chalkos-kubernetes.service` and `kubelet.service`, and starts them when they are stopped. |\n",
		"\n`when` of `kubernetes`:\n\n```text\ncel.bind(d, config[\"kubernetes.chalkos.dev/v1alpha1\"].Node, d)",
		// A diagnostic's command shows without store paths, and a script of several lines follows
		// the table; its parameters list the required ones first, each with its range, values or
		// pattern and its default.
		"| Diagnostic | Does | Parameters | Role | Capabilities |\n| --- | --- | --- | --- | --- |\n" +
			"| `ping`{ #diagnostic-ping } | Sends ICMP echo requests to an address. Runs `ping -n -w 10 -c {count} {address}`. | `address`, address; `count`, int from 1 to 10, default `4` | operator | `CAP_NET_RAW` |\n" +
			"| `route-get`{ #diagnostic-route-get } | The route the kernel takes to an address. Runs `ip -json route get {address}`. | `address`, address | reader | — |\n" +
			"| `routes`{ #diagnostic-routes } | The routes of one family in one table. Runs `ip -json -family {family} route show table {table}`. | `family`, enum of `inet` or `inet6`, default `inet`; `table`, pattern <code>&#94;&#40;main&#124;local&#124;default&#124;all&#124;&#91;0&#45;9&#93;&#43;&#41;&#36;</code>, default `main` | reader | — |\n" +
			"| `tcp-connect`{ #diagnostic-tcp-connect } | Opens a TCP connection to an address and port. Runs `bash -c <script> tcp-connect {address} {port}`, with the script after the table. | `address`, address; `port`, int from 1 to 65535 | operator | — |\n" +
			"\nScript of `tcp-connect`:\n\n```text\nif : <>\"/dev/tcp/$1/$2\"; then\n  echo \"connected to $1 port $2\"\nfi\n```\n",
		"| `crictl-pods`{ #diagnostic-crictl-pods } | The pods the kubelet runs, as crictl pods prints them. Runs `crictl pods`. | — | reader | — |\n",
		// A validator's command is its program, without its store path, with validate and its name.
		"The validators router images add.\n\n| Validator | Inputs | Command |\n| --- | --- | --- |\n" +
			"| `router`{ #validator-router } | `Router`, `FirewallZone`, `VRF`, `Network` | `chalkos-render validate router` |\n",
		// The router image's built-ins are those it adds to the image without Kubernetes.
		"| 1 | — | No FirewallZone is named local. | `refuse` | `!(\"local\" in documents)` | a zone is named local |\n",
		// An output of every image that the router image declares otherwise is listed again, as
		// the router image declares it, under an anchor of its section.
		"The outputs router images add, and the output `networkd` of every image as router images declare it.\n\n" +
			"| Output | Inputs | Directory | Renderer | Check |\n| --- | --- | --- | --- | --- |\n" +
			"| `networkd`{ #outputs-router-images-networkd } | `Link`, `NetDev`, `Network`, `VRF` | `/run/systemd/network` | Command `chalkos-render router-networkd chalkos-networkd-schemas` | no |\n" +
			"| `router-nftables`{ #output-router-nftables } | `Router`, `FirewallZone` | `/run/chalkos/outputs/router-nftables` | Command `chalkos-render router-nftables 50000` | yes |\n",
		"The effects router images add.\n\n",
		"| `router-nftables`{ #effect-router-nftables } | The output `router-nftables` changed. | Reloads `chalkos-firewall.service`. |\n",
		"| `traceroute`{ #diagnostic-traceroute } | The routers on the path to an address. Runs `traceroute -n -m 30 {address}`. | `address`, address | operator | — |\n",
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
	if every := got[:strings.Index(got, "### Images with Kubernetes { #outputs-kubernetes }")]; strings.Contains(every, "#output-kubelet") {
		t.Errorf("an output of the default image alone is listed for every image")
	}
}

func TestWriteBuiltinsRefusesWhatOnlyThePlainImageHas(t *testing.T) {
	plain := editedImage(t, "plain", "effects.json", func(string) string {
		return `{"ntp":{"chalkd":"","kinds":["TimeSync"],"outputs":[],"reload":[],"restart":["ntp.service"],"run":[],"start":false,"when":""}}`
	})
	err := writeBuiltins(filepath.Join(t.TempDir(), "builtins.md"), "testdata/builtins/default", plain, "testdata/builtins/router")
	if err == nil || !strings.Contains(err.Error(), "effect ntp") {
		t.Errorf("error %v, want one naming the effect ntp", err)
	}
}

func TestWriteBuiltinsRefusesARuleOnlyThePlainImageHas(t *testing.T) {
	plain := editedImage(t, "plain", "schemas/storage.chalkos.dev_v1alpha1_Volume.json", func(s string) string {
		changed := strings.Replace(s, `"self != ''"`, `"self != 'x'"`, 1)
		if changed == s {
			t.Fatal("the plain image's Volume has no rule self != ''")
		}
		return changed
	})
	err := writeBuiltins(filepath.Join(t.TempDir(), "builtins.md"), "testdata/builtins/default", plain, "testdata/builtins/router")
	if err == nil || !strings.Contains(err.Error(), "a rule of Volume that the default image lacks: self != 'x'") {
		t.Errorf("error %v, want one naming the rule of Volume", err)
	}
}

// The sections of every image show the default image's built-ins, so it declares each of the
// plain image's alike.
func TestWriteBuiltinsRefusesWhatTheDefaultImageDeclaresOtherwise(t *testing.T) {
	router, err := os.ReadFile("testdata/builtins/router/outputs.json")
	if err != nil {
		t.Fatal(err)
	}
	def := editedImage(t, "default", "outputs.json", func(string) string { return string(router) })
	err = writeBuiltins(filepath.Join(t.TempDir(), "builtins.md"), def, "testdata/builtins/plain", "testdata/builtins/router")
	if err == nil || !strings.Contains(err.Error(), "output networkd") {
		t.Errorf("error %v, want one naming the output networkd", err)
	}
}

// A fact the router images declare otherwise takes the section's anchor, by its name in lower
// case, as the fact of every image keeps the plain one.
func TestWriteFactsAnchorsAChangedFactInTheSection(t *testing.T) {
	var b strings.Builder
	img := builtinImage{facts: map[string]facts.Definition{"bootId": {File: "/proc/sys/kernel/random/boot_id"}}}
	writeFacts(&b, "facts-router-images", "The facts router images add.", []string{"bootId"}, []string{"bootId"}, img)
	if !strings.Contains(b.String(), "| `bootId`{ #facts-router-images-bootid } |") {
		t.Errorf("section:\n%s\nlacks the row of bootId by the section's anchor", b.String())
	}
}

// The intro of a flavor's section names the built-ins the flavor's images declare otherwise.
func TestFlavorIntro(t *testing.T) {
	for _, c := range []struct {
		changed []string
		want    string
	}{
		{nil, "The outputs router images add."},
		{[]string{"networkd", "sysctl"}, "The outputs router images add, and the outputs `networkd` and `sysctl` of every image as router images declare them."},
	} {
		if got := flavorIntro("The outputs router images add", "output", "router images", c.changed); got != c.want {
			t.Errorf("flavorIntro(%q) = %q, want %q", c.changed, got, c.want)
		}
	}
}

// editedImage copies the test image testdata/builtins/<name> and rewrites its file with edit.
func editedImage(t *testing.T, name, file string, edit func(string) string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "builtins", name))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, file)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(edit(string(data))), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A diagnostic both flavors add keeps the plain anchor with images with Kubernetes and takes the
// section's with router images.
func TestWritePartAnchorsWhatBothFlavorsAdd(t *testing.T) {
	def := diagnostics.Definition{Description: "Sessions.", Command: []string{"/bin/vtysh"}, Role: "reader"}
	d := builtinImage{diagnostics: map[string]diagnostics.Definition{"bgp-summary": def}}
	r := builtinImage{diagnostics: map[string]diagnostics.Definition{"bgp-summary": def}}
	var b strings.Builder
	if err := writePart(&b, "diagnostic", "Diagnostics", "intro\n", "declares", d, builtinImage{}, r, writeDiagnostics, func(i builtinImage) map[string]diagnostics.Definition { return i.diagnostics }); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"`bgp-summary`{ #diagnostic-bgp-summary }", "`bgp-summary`{ #diagnostics-router-images-bgp-summary }"} {
		if strings.Count(b.String(), want) != 1 {
			t.Errorf("the page holds %q %d times:\n%s", want, strings.Count(b.String(), want), b.String())
		}
	}
}

// A kind whose name two groups share takes its group in the anchor of its rules.
func TestWriteRulesSectionAnchorsASharedName(t *testing.T) {
	var b strings.Builder
	kind := schema.Kind{APIVersion: "router.chalkos.dev/v1alpha1", Kind: "BGPPeer"}
	rules := []kindRules{{kind, []builtinRule{{Rule: schema.Rule{Rule: "self == oldSelf"}, field: "spec.asn"}}}}
	writeRulesSection(&b, "rules-router-images", "The rules.", rules, map[string]bool{}, map[string]bool{"BGPPeer": true})
	if !strings.Contains(b.String(), "#### BGPPeer { #rules-bgppeer-router }") {
		t.Errorf("section:\n%s\nlacks the rules of BGPPeer by its group", b.String())
	}
}
