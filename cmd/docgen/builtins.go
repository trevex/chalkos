package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/trevex/chalkos/pkg/contract"
	"github.com/trevex/chalkos/pkg/diagnostics"
	"github.com/trevex/chalkos/pkg/effects"
	"github.com/trevex/chalkos/pkg/facts"
	"github.com/trevex/chalkos/pkg/outputs"
	"github.com/trevex/chalkos/pkg/rules"
	"github.com/trevex/chalkos/pkg/schema"
)

// builtinsDescription is the description of the page of built-ins.
const builtinsDescription = "The change rules, facts, validators, outputs, effects and diagnostics that chalkos's images declare"

// builtinsIntro opens the page of built-ins, after its front matter.
const builtinsIntro = "# Built-ins\n\n" +
	"This page is for image authors and operators who want to know why a node refused a config,\n" +
	"what a delivery reloads and restarts, or what `chalkctl node diag` runs. It lists the change\n" +
	"rules, facts, validators, outputs, effects and diagnostics that chalkos's own modules declare:\n" +
	"those of every image, and those that images with Kubernetes and router images add. An extension\n" +
	"declares more with the [Extension API](extension-api.md), and its validators, outputs, effects\n" +
	"and diagnostics take names other than these.\n"

// builtinsSources closes the page of built-ins.
const builtinsSources = "\nSources: the schemas, `facts.json`, `validators.json`, `outputs.json`, `effects.json` and\n" +
	"`diagnostics.json` that an image holds in `/etc/chalkos`, of an image with the Kubernetes flavor,\n" +
	"of one without a flavor and of a router image, which the node modules in `modules/node/`\n" +
	"declare.\n"

// The openings of the page's sections.
const (
	validatorsIntro = "A validator checks what several documents mean together, which no rule of one kind sees,\n" +
		"after the change rules and before the outputs render. [Validate config with a\n" +
		"program](../build/validate-config.md) describes them. Each table gives the kinds a validator\n" +
		"reads and the command chalkd runs it as. `chalkctl validate` runs the validators it links, the\n" +
		"router flavor's `router`, whose refusals the pages of [Run a router](../router/index.md) list.\n"
	rulesIntro = "A change rule refuses a config that breaks it before the node applies any of it.\n" +
		"[Guard changes with rules and facts](../build/guard-changes.md) describes how rules are written\n" +
		"and where they run. Each table holds a kind's rules: the field a field rule sits on, or `—` for\n" +
		"a kind rule, which sees all of the kind's documents; what the rule guards; what a change it\n" +
		"refuses takes, `refuse`, `reset` or `reinstall`; the CEL expression, which holds for a config\n" +
		"the rule accepts; and the message, or the CEL expression that builds it. An expression too long\n" +
		"for its row follows the table.\n"
	factsIntro = "A fact is node state that change rules and the `when` of effects read as `facts.<name>`. A\n" +
		"file fact is the JSON content of a file, and null while the file is missing; a command fact is\n" +
		"the JSON a program prints.\n"
	outputsIntro = "An output is a set of config files that chalkd renders from the node's documents at every\n" +
		"delivery and boot. [Render config files](../build/render-config.md) describes them. Each table\n" +
		"gives the kinds an output reads, the directory services read its files in, its renderer, and\n" +
		"whether a check runs on the rendered files before a delivery changes anything.\n"
	effectsIntro = "An effect is what a delivery does to the node's services once it is applied.\n" +
		"[React to changes](../build/react-to-changes.md) describes them and the order chalkd takes them\n" +
		"in. A `when` too long for its row follows the table.\n"
	diagnosticsIntro = "A diagnostic is a read-only command of the image that chalkd runs on the node for a client,\n" +
		"in a transient systemd unit with a sandbox of its own, as\n" +
		"[`chalkctl node diag`](cli/chalkctl_node_diag.md) does. Each table gives what a diagnostic\n" +
		"shows and the command it runs, its parameters, the least client role that runs it and the\n" +
		"capabilities its run gets. A script of several lines follows the table.\n"
)

// builtinRule is a change rule of a kind: of the kind itself, whose field is empty, or of one of
// its fields.
type builtinRule struct {
	schema.Rule
	field string
}

// kindRules are the change rules of a kind.
type kindRules struct {
	kind  schema.Kind
	rules []builtinRule
}

// builtinImage is what an image's rules image holds of its built-ins: its kinds' rules, in the
// order of the page of config kinds, and its facts, validators, outputs, effects and diagnostics by
// name.
type builtinImage struct {
	kinds       []kindRules
	facts       map[string]facts.Definition
	validators  map[string]outputs.Validator
	outputs     map[string]outputs.Definition
	effects     map[string]effects.Definition
	diagnostics map[string]diagnostics.Definition
	// declared are the kinds of the image's schemas.
	declared []schema.Kind
}

// writeBuiltins writes the built-ins page from three rules images, as
// system.build.chalkosRulesImage lays them out: one with the Kubernetes flavor at def, one without
// a flavor at plain and a router image's at router. The plain image's built-ins are every
// image's; the rest belong to images with Kubernetes or router images, and one of every image that
// the router image declares otherwise is listed again with router images.
func writeBuiltins(page, def, plain, router string) error {
	d, err := readBuiltinImage(def)
	if err != nil {
		return err
	}
	p, err := readBuiltinImage(plain)
	if err != nil {
		return err
	}
	r, err := readBuiltinImage(router)
	if err != nil {
		return err
	}

	var b strings.Builder
	b.WriteString(frontMatter("Built-ins", builtinsDescription))
	b.WriteString(builtinsIntro)

	everyRules, kubeRules, err := splitRules(d.kinds, p.kinds, "the default image")
	if err != nil {
		return err
	}
	_, routerRules, err := splitRules(r.kinds, p.kinds, "the router image")
	if err != nil {
		return err
	}
	fmt.Fprintf(&b, "\n## Change rules { #change-rules }\n\n%s", rulesIntro)
	taken := map[string]bool{}
	shared := sharedKindNames(d.declared, p.declared, r.declared)
	writeRulesSection(&b, "rules-every-image", "The rules of the kinds every image accepts.", everyRules, taken, shared)
	writeRulesSection(&b, "rules-kubernetes", "The rules of the kinds that images with Kubernetes accept, and those they add to other kinds.", kubeRules, taken, shared)
	writeRulesSection(&b, "rules-router-images", "The rules of the kinds that router images accept, and those they add to other kinds.", routerRules, taken, shared)

	parts := []error{
		writePart(&b, "fact", "Facts", factsIntro, "declares", d, p, r, writeFacts, func(i builtinImage) map[string]facts.Definition { return i.facts }),
		writePart(&b, "validator", "Validators", validatorsIntro, "runs", d, p, r, writeValidators, func(i builtinImage) map[string]outputs.Validator { return i.validators }),
		writePart(&b, "output", "Outputs", outputsIntro, "renders", d, p, r, writeOutputs, func(i builtinImage) map[string]outputs.Definition { return i.outputs }),
		writePart(&b, "effect", "Effects", effectsIntro, "declares", d, p, r, writeEffects, func(i builtinImage) map[string]effects.Definition { return i.effects }),
		writePart(&b, "diagnostic", "Diagnostics", diagnosticsIntro, "declares", d, p, r, writeDiagnostics, func(i builtinImage) map[string]diagnostics.Definition { return i.diagnostics }),
	}
	if err := errors.Join(parts...); err != nil {
		return err
	}
	b.WriteString(builtinsSources)
	return os.WriteFile(page, []byte(b.String()), 0o644)
}

// writePart writes the section of one sort of built-in, such as "fact", under heading: those of
// every image, which every image declares, runs or renders as verb says, those images with
// Kubernetes add, and those router images add or declare otherwise. write writes a subsection of
// them, and of reads the sort from an image.
func writePart[T any](b *strings.Builder, sort, heading, intro, verb string, d, p, r builtinImage, write func(b *strings.Builder, anchor, intro string, names, anchored []string, img builtinImage), of func(builtinImage) map[string]T) error {
	every, kube, err := splitEvery(sort, of(d), of(p))
	if err != nil {
		return err
	}
	_, router, changed, err := split(sort, "the router image", of(r), of(p))
	if err != nil {
		return err
	}
	plural := sort + "s"
	fmt.Fprintf(b, "\n## %s { #%s }\n\n%s", heading, plural, intro)
	write(b, plural+"-every-image", "The "+plural+" every image "+verb+".", every, nil, d)
	write(b, plural+"-kubernetes", "The "+plural+" images with Kubernetes add.", kube, nil, d)
	// A built-in that both flavors' images add, such as FRR's diagnostics, takes the router
	// section's anchor there, as its row with images with Kubernetes keeps the plain one.
	both := slices.DeleteFunc(slices.Clone(router), func(n string) bool { return !slices.Contains(kube, n) })
	write(b, plural+"-router-images", flavorIntro("The "+plural+" router images add", sort, "router images", changed), sortedUnion(router, changed), sortedUnion(changed, both), r)
	return nil
}

// readBuiltinImage reads the schemas, facts.json, validators.json, outputs.json, effects.json and
// diagnostics.json of a rules image, and the change rules of its kinds as the evaluator compiles
// them.
func readBuiltinImage(dir string) (builtinImage, error) {
	var img builtinImage
	// contract.Load takes a missing file for an image that declares none, but a rules image holds
	// all five.
	for _, name := range []string{contract.FactsFile, contract.ValidatorsFile, contract.OutputsFile, contract.EffectsFile, contract.DiagnosticsFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return img, err
		}
	}
	c, err := contract.Load(dir)
	if err != nil {
		return img, err
	}
	set, err := c.Rules()
	if err != nil {
		return img, fmt.Errorf("%s: %w", dir, err)
	}
	img.kinds = kindsRules(set)
	img.declared = c.Schemas.Kinds()
	img.facts, img.validators, img.outputs, img.effects, img.diagnostics = c.Facts, c.Validators, c.Outputs, c.Effects, c.Diagnostics
	return img, nil
}

// kindsRules are the rules of set by kind, in the order of the page of config kinds, each kind's
// in the set's order: its own, then its fields' by path, each field written as on the page of
// config kinds.
func kindsRules(set *rules.Set) []kindRules {
	byKind := map[schema.Kind][]builtinRule{}
	for _, p := range set.Programs {
		byKind[p.Kind] = append(byKind[p.Kind], builtinRule{Rule: p.Rule, field: schema.FieldPath(p.Path)})
	}
	var kinds []kindRules
	for _, k := range slices.SortedFunc(maps.Keys(byKind), compareKinds) {
		kinds = append(kinds, kindRules{k, byKind[k]})
	}
	return kinds
}

// compareKinds orders kinds as compareGroupKind does.
func compareKinds(a, b schema.Kind) int {
	return compareGroupKind(a.Group(), a.Kind, b.Group(), b.Kind)
}

// splitRules splits the rules of the kinds of def, the image named image, into those of every
// image, which the plain image has as well, and those its flavor adds. A rule of the plain image
// that def lacks fails it.
func splitRules(def, plain []kindRules, image string) (every, added []kindRules, err error) {
	inDefault := map[string][]builtinRule{}
	for _, k := range def {
		inDefault[k.kind.Kind] = k.rules
	}
	inPlain := map[string][]builtinRule{}
	for _, k := range plain {
		inPlain[k.kind.Kind] = k.rules
		for _, r := range k.rules {
			if !slices.Contains(inDefault[k.kind.Kind], r) {
				return nil, nil, fmt.Errorf("the image without Kubernetes has a rule of %s that %s lacks: %s", k.kind.Kind, image, r.Rule.Rule)
			}
		}
	}
	for _, k := range def {
		var shared, more []builtinRule
		for _, r := range k.rules {
			if slices.Contains(inPlain[k.kind.Kind], r) {
				shared = append(shared, r)
			} else {
				more = append(more, r)
			}
		}
		if len(shared) > 0 {
			every = append(every, kindRules{k.kind, shared})
		}
		if len(more) > 0 {
			added = append(added, kindRules{k.kind, more})
		}
	}
	return every, added, nil
}

// split splits the built-ins of a sort of def, the image named image, into those of every image,
// which the plain image has alike, those its flavor adds, and those of every image that its flavor
// declares otherwise, such as an output it renders with another renderer, each by name. A
// built-in of the plain image that def lacks fails it.
func split[T any](sort, image string, def, plain map[string]T) (every, added, changed []string, err error) {
	for _, name := range slices.Sorted(maps.Keys(plain)) {
		if _, ok := def[name]; !ok {
			return nil, nil, nil, fmt.Errorf("the image without Kubernetes has the %s %s, which %s lacks", sort, name, image)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(def)) {
		p, ok := plain[name]
		switch {
		case !ok:
			added = append(added, name)
		case reflect.DeepEqual(def[name], p):
			every = append(every, name)
		default:
			changed = append(changed, name)
		}
	}
	return every, added, changed, nil
}

// splitEvery splits the built-ins of a sort of the default image as split does. The sections of
// every image show them as the default image declares them, so a built-in of the plain image that
// it declares otherwise fails it.
func splitEvery[T any](sort string, def, plain map[string]T) (every, added []string, err error) {
	every, added, changed, err := split(sort, "the default image", def, plain)
	if err == nil && len(changed) > 0 {
		err = fmt.Errorf("the default image declares the %s %s otherwise than the image without Kubernetes", sort, changed[0])
	}
	return every, added, err
}

// flavorIntro is the opening of a flavor's section, intro without its full stop, which names the
// built-ins of every image that the flavor's images declare otherwise.
func flavorIntro(intro, sort, images string, changed []string) string {
	switch len(changed) {
	case 0:
		return intro + "."
	case 1:
		return fmt.Sprintf("%s, and the %s %s of every image as %s declare it.", intro, sort, code(changed[0]), images)
	}
	return fmt.Sprintf("%s, and the %ss %s of every image as %s declare them.", intro, sort, andList(codes(changed), "and"), images)
}

// sortedUnion is the names of a and b, sorted.
func sortedUnion(a, b []string) []string {
	return slices.Sorted(slices.Values(append(slices.Clone(a), b...)))
}

// rowAnchor is the anchor of a built-in's row: <prefix>-<name>, or, for one of anchored, the
// section's anchor and the name, such as #outputs-router-images-networkd. anchored are the
// built-ins whose rows take the section's anchor: those of every image the section's images
// declare otherwise, and those another flavor's section lists too.
func rowAnchor(prefix, section, name string, anchored []string) string {
	if slices.Contains(anchored, name) {
		return section + "-" + name
	}
	return prefix + "-" + name
}

// inlineLimit is the length of the longest CEL expression a table's row holds; longer ones, and
// those of several lines, follow the table.
const inlineLimit = 100

func inline(expr string) bool { return len(expr) <= inlineLimit && !strings.Contains(expr, "\n") }

// textBlock is s as a plain code block, fenced with more backticks than it holds in a row.
func textBlock(s string) string {
	fence := "```"
	for strings.Contains(s, fence) {
		fence += "`"
	}
	return fence + "text\n" + strings.TrimRight(s, "\n") + "\n" + fence + "\n"
}

// writeRulesSection writes a section of change rules: a heading and a table per kind. A kind's
// anchor is #rules-<kind>, or #<anchor>-<kind>, such as #rules-kubernetes-<kind>, for the rules a
// flavor adds to a kind whose anchor is in taken already. A kind whose name another group's kind
// carries takes the group in its anchor, as on the page of config kinds.
func writeRulesSection(b *strings.Builder, anchor, intro string, kinds []kindRules, taken, shared map[string]bool) {
	fmt.Fprintf(b, "\n### %s { #%s }\n\n", sectionHeading(anchor), anchor)
	if len(kinds) == 0 {
		b.WriteString("None.\n")
		return
	}
	b.WriteString(intro + "\n")
	for _, k := range kinds {
		id := "rules-" + kindAnchor(k.kind, shared)
		if taken[id] {
			id = anchor + "-" + kindAnchor(k.kind, shared)
		}
		taken[id] = true
		fmt.Fprintf(b, "\n#### %s { #%s }\n\n", k.kind.Kind, id)
		b.WriteString("| Rule | Field | Guards | Takes | Expression | Message |\n| --- | --- | --- | --- | --- | --- |\n")
		var after []string
		for i, r := range k.rules {
			n := i + 1
			field := "—"
			if r.field != "" {
				field = code(r.field)
			}
			expr := "after the table"
			if inline(r.Rule.Rule) {
				expr = code(r.Rule.Rule)
			} else {
				after = append(after, fmt.Sprintf("\nExpression of rule %d:\n\n%s", n, textBlock(r.Rule.Rule)))
			}
			var msg string
			switch {
			case r.MessageExpression == "":
				msg = strings.Join(strings.Fields(r.Message), " ")
			case inline(r.MessageExpression):
				msg = code(r.MessageExpression)
			default:
				msg = "after the table"
				after = append(after, fmt.Sprintf("\nMessage of rule %d:\n\n%s", n, textBlock(r.MessageExpression)))
			}
			guards := "—"
			if r.Description != "" {
				guards = tableCell(strings.Join(strings.Fields(r.Description), " "))
			}
			fmt.Fprintf(b, "| %d | %s | %s | %s | %s | %s |\n", n, field, guards, code(string(r.Takes)), tableCell(expr), tableCell(msg))
		}
		b.WriteString(strings.Join(after, ""))
	}
}

// storePath is a path of the Nix store, which the page shows by its last component without the
// hash.
var storePath = regexp.MustCompile(`/nix/store/[0-9a-z]{32}-[^\s"']*`)

// stripStore shows each store path of a command by the name of its program or file.
func stripStore(s string) string {
	return storePath.ReplaceAllStringFunc(s, func(p string) string {
		return path.Base(strings.TrimPrefix(p, "/nix/store/")[33:])
	})
}

// stripArgv is argv with stripStore applied to each argument.
func stripArgv(argv []string) []string {
	out := make([]string, len(argv))
	for i, arg := range argv {
		out[i] = stripStore(arg)
	}
	return out
}

var (
	readFact = regexp.MustCompile(`\b(?:facts|oldFacts)\.([a-z][A-Za-z0-9]*)`)
	readKind = regexp.MustCompile(`\b(?:config|oldConfig)\["[^"]*"\]\.([A-Z][A-Za-z0-9]*)`)
)

// matches are the names the first group of re matches in exprs, sorted and without repeats.
func matches(re *regexp.Regexp, exprs ...string) []string {
	var names []string
	for _, e := range exprs {
		for _, m := range re.FindAllStringSubmatch(e, -1) {
			names = append(names, m[1])
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// andList joins items as a list in a sentence: "a", "a and b", "a, b and c".
func andList(items []string, conj string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " " + conj + " " + items[len(items)-1]
}

func codes(items []string) []string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = code(s)
	}
	return out
}

// writeFacts writes a section of facts, and which of the default image's kinds and effects read
// each.
func writeFacts(b *strings.Builder, anchor, intro string, names, anchored []string, img builtinImage) {
	writeSubsection(b, anchor, intro, len(names))
	if len(names) == 0 {
		return
	}
	b.WriteString("| Fact | Reads | Read by |\n| --- | --- | --- |\n")
	for _, name := range names {
		f := img.facts[name]
		var reads string
		switch {
		case len(f.Command) > 0:
			reads = "what " + code(strings.Join(stripArgv(f.Command), " ")) + " prints"
			if len(f.Inputs) > 0 {
				var inputs []string
				for _, in := range f.Inputs {
					if in == "fallbackSecret" {
						inputs = append(inputs, "the fallback secret")
					} else {
						inputs = append(inputs, code(in))
					}
				}
				reads += ", given " + andList(inputs, "and")
			}
		case len(f.Fields) > 0:
			key := "key"
			if len(f.Fields) > 1 {
				key = "keys"
			}
			reads = fmt.Sprintf("the %s %s of the file %s", key, andList(codes(f.Fields), "and"), code(f.File))
			if f.HashOthers {
				reads += ", and the SHA-256 of each other key"
			}
		case f.HashOthers:
			reads = "the SHA-256 of each key of the file " + code(f.File)
		default:
			reads = "file " + code(f.File)
		}
		var kinds, effects []string
		for _, k := range img.kinds {
			for _, r := range k.rules {
				if slices.Contains(matches(readFact, r.Rule.Rule, r.MessageExpression), name) {
					kinds = append(kinds, k.kind.Kind)
					break
				}
			}
		}
		for _, e := range slices.Sorted(maps.Keys(img.effects)) {
			if slices.Contains(matches(readFact, img.effects[e].When), name) {
				effects = append(effects, e)
			}
		}
		var by []string
		if len(kinds) > 0 {
			by = append(by, "the rules of "+andList(codes(kinds), "and"))
		}
		if len(effects) > 0 {
			by = append(by, "the effects "+andList(codes(effects), "and"))
		}
		readBy := "—"
		if len(by) > 0 {
			readBy = sentence(strings.Join(by, ", and "))
		}
		fmt.Fprintf(b, "| `%s`{ #%s } | %s | %s |\n", name, strings.ToLower(rowAnchor("fact", anchor, name, anchored)), tableCell(sentence(reads)), readBy)
	}
}

// writeOutputs writes a section of outputs.
func writeOutputs(b *strings.Builder, anchor, intro string, names, anchored []string, img builtinImage) {
	defs := img.outputs
	writeSubsection(b, anchor, intro, len(names))
	if len(names) == 0 {
		return
	}
	b.WriteString("| Output | Inputs | Directory | Renderer | Check |\n| --- | --- | --- | --- | --- |\n")
	for _, name := range names {
		o := defs[name]
		check := "no"
		if len(o.Check) > 0 {
			check = "yes"
		}
		fmt.Fprintf(b, "| `%s`{ #%s } | %s | %s | %s | %s |\n",
			name, rowAnchor("output", anchor, name, anchored), strings.Join(codes(o.Inputs), ", "), code(o.Dir), tableCell(renderer(o.Render)), check)
	}
}

// writeValidators writes a section of validators, each with the kinds it reads and the command
// chalkd runs it as: its program with validate and its name.
func writeValidators(b *strings.Builder, anchor, intro string, names, anchored []string, img builtinImage) {
	defs := img.validators
	writeSubsection(b, anchor, intro, len(names))
	if len(names) == 0 {
		return
	}
	b.WriteString("| Validator | Inputs | Command |\n| --- | --- | --- |\n")
	for _, name := range names {
		v := defs[name]
		command := strings.Join(append(stripArgv(v.Program), "validate", name), " ")
		fmt.Fprintf(b, "| `%s`{ #%s } | %s | %s |\n", name, rowAnchor("validator", anchor, name, anchored), strings.Join(codes(v.Inputs), ", "), code(command))
	}
}

// renderer describes an output's render command: one of chalkosLib.render's renderers, or a
// command.
func renderer(render []string) string {
	words := stripArgv(render)
	switch {
	case len(words) == 4 && words[0] == "chalkos-render" && words[1] == "template":
		return "Go template " + code(words[2])
	case len(words) >= 2 && words[0] == "chalkos-render" && words[1] == "documents":
		return "The documents of " + andList(codes(words[2:]), "and")
	case len(words) == 1 && strings.HasPrefix(words[0], "chalkos-render-jq-"):
		return "jq program " + code(strings.TrimPrefix(words[0], "chalkos-render-jq-")+".jq")
	}
	return "Command " + code(strings.Join(words, " "))
}

// writeEffects writes a section of effects, each with when it fires and what it does.
func writeEffects(b *strings.Builder, anchor, intro string, names, anchored []string, img builtinImage) {
	defs := img.effects
	writeSubsection(b, anchor, intro, len(names))
	if len(names) == 0 {
		return
	}
	b.WriteString("| Effect | Fires when | Does |\n| --- | --- | --- |\n")
	var after []string
	for _, name := range names {
		e := defs[name]
		var fires []string
		switch len(e.Outputs) {
		case 0:
		case 1:
			fires = append(fires, "the output "+code(e.Outputs[0])+" changed")
		default:
			fires = append(fires, "one of the outputs "+andList(codes(e.Outputs), "and")+" changed")
		}
		if len(e.Kinds) > 0 {
			fires = append(fires, "the documents of "+andList(codes(e.Kinds), "or")+", or a value of a Secret they reference, changed")
		}
		if e.When != "" {
			if inline(e.When) {
				fires = append(fires, code(e.When)+" holds")
			} else {
				var reads []string
				if kinds := matches(readKind, e.When); len(kinds) > 0 {
					reads = append(reads, "the documents of "+andList(codes(kinds), "and"))
				}
				if facts := matches(readFact, e.When); len(facts) > 0 {
					word := "fact"
					if len(facts) > 1 {
						word = "facts"
					}
					reads = append(reads, "the "+word+" "+andList(codes(facts), "and"))
				}
				w := "the `when` after the table holds"
				if len(reads) > 0 {
					w += ", which reads " + andList(reads, "and")
				}
				fires = append(fires, w)
				after = append(after, fmt.Sprintf("\n`when` of `%s`:\n\n%s", name, textBlock(e.When)))
			}
		}
		var does []string
		if len(e.After) > 0 {
			does = append(does, "Runs after "+andList(codes(e.After), "and")+" when those effects are due.")
		}
		if e.WaitFor != nil {
			does = append(does, fmt.Sprintf("Waits up to %d seconds for %s.", e.WaitFor.TimeoutSeconds, e.WaitFor.Description))
		}
		if len(e.Reload) > 0 {
			does = append(does, sentence("reloads "+andList(codes(e.Reload), "and")))
		}
		if len(e.Run) > 0 {
			does = append(does, sentence("runs "+code(strings.Join(stripArgv(e.Run), " "))))
		}
		if len(e.Restart) > 0 {
			s := "restarts " + andList(codes(e.Restart), "and")
			if e.Start {
				s += ", and starts them when they are stopped"
			}
			does = append(does, sentence(s))
		}
		if e.Chalkd != "" {
			does = append(does, "Runs chalkd's action "+code(e.Chalkd)+".")
		}
		fmt.Fprintf(b, "| `%s`{ #%s } | %s | %s |\n",
			name, rowAnchor("effect", anchor, name, anchored), tableCell(sentence(strings.Join(fires, ", or "))), tableCell(strings.Join(does, " ")))
	}
	b.WriteString(strings.Join(after, ""))
}

// writeDiagnostics writes a section of diagnostics, each with what it shows and runs, its
// parameters, its role and the capabilities of its run.
func writeDiagnostics(b *strings.Builder, anchor, intro string, names, anchored []string, img builtinImage) {
	defs := img.diagnostics
	writeSubsection(b, anchor, intro, len(names))
	if len(names) == 0 {
		return
	}
	b.WriteString("| Diagnostic | Does | Parameters | Role | Capabilities |\n| --- | --- | --- | --- | --- |\n")
	var after []string
	for _, name := range names {
		d := defs[name]
		// An argument of several lines, such as a shell's script, follows the table.
		var args, scripts []string
		for _, arg := range d.Command {
			if strings.Contains(arg, "\n") {
				scripts = append(scripts, stripStore(arg))
				arg = "<script>"
			}
			args = append(args, stripStore(arg))
		}
		does := strings.Join(strings.Fields(d.Description), " ") + " Runs " + code(strings.Join(args, " "))
		if len(scripts) > 0 {
			does += ", with the script after the table"
			after = append(after, fmt.Sprintf("\nScript of `%s`:\n\n%s", name, textBlock(strings.Join(scripts, "\n"))))
		}
		does += "."
		params := "—"
		if ps := d.ParameterNames(); len(ps) > 0 {
			cells := make([]string, len(ps))
			for i, p := range ps {
				cells[i] = parameterCell(p, d.Parameters[p])
			}
			params = strings.Join(cells, "; ")
		}
		caps := "—"
		if len(d.Capabilities) > 0 {
			caps = strings.Join(codes(d.Capabilities), ", ")
		}
		fmt.Fprintf(b, "| `%s`{ #%s } | %s | %s | %s | %s |\n", name, rowAnchor("diagnostic", anchor, name, anchored), tableCell(does), tableCell(params), d.Role, caps)
	}
	b.WriteString(strings.Join(after, ""))
}

// parameterCell describes a diagnostic's parameter: its name, its type with its range, values or
// pattern, and its default, or that a call may leave it out.
func parameterCell(name string, p diagnostics.Parameter) string {
	s := code(name) + ", " + p.Type
	switch p.Type {
	case diagnostics.TypeInt:
		switch {
		case p.Min != nil && p.Max != nil:
			s += fmt.Sprintf(" from %d to %d", *p.Min, *p.Max)
		case p.Min != nil:
			s += fmt.Sprintf(" of at least %d", *p.Min)
		case p.Max != nil:
			s += fmt.Sprintf(" of at most %d", *p.Max)
		}
	case diagnostics.TypeEnum:
		s += " of " + andList(codes(p.Values), "or")
	case diagnostics.TypePattern:
		s += " " + code(p.Regex)
	}
	switch {
	case p.Default != "":
		s += ", default " + code(p.Default)
	case p.Optional:
		s += ", optional"
	}
	return s
}

// sectionHeadings are the headings of a part's sections, by their anchors less the part's name:
// the built-ins of every image, and those images with a flavor add.
var sectionHeadings = map[string]string{
	"every-image":   "Every image",
	"kubernetes":    "Images with Kubernetes",
	"router-images": "Router images",
}

// sectionHeading is the heading of the section anchor, such as outputs-router-images.
func sectionHeading(anchor string) string {
	_, section, _ := strings.Cut(anchor, "-")
	return sectionHeadings[section]
}

// writeSubsection writes the heading of a section's built-ins of every image, or of the images
// with a flavor, and its opening.
func writeSubsection(b *strings.Builder, anchor, intro string, n int) {
	fmt.Fprintf(b, "\n### %s { #%s }\n\n", sectionHeading(anchor), anchor)
	if n == 0 {
		b.WriteString("None.\n")
		return
	}
	b.WriteString(intro + "\n\n")
}
