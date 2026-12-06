---
title: "Extension API"
description: "The options and chalkosLib helpers that an extension declares kinds, facts, outputs, validators, effects and diagnostics with"
---

# Extension API

This page is for authors of extensions, the NixOS modules that declare config kinds of their
own, read a node's documents in a service, check them with programs, react when they change, and
give operators diagnostics. It lists the options the node modules give an extension and the
helpers of `chalkosLib`. The Build pages show them at work, from
[Declare a config kind](../build/declare-a-kind.md) to
[Add a diagnostic](../build/add-a-diagnostic.md). [Extension runtime](extension-runtime.md) lists
what an extension's rules, templates and programs read, and the limits they run within.

## Kinds { #kinds }

The config kinds an image accepts, and the kinds a unit reads.

### `chalkos.kinds` { #chalkoskinds }

Type: map of submodule · Default: `{ }` · Declared in: [modules/node/kinds/default.nix](https://github.com/trevex/chalkos/blob/main/modules/node/kinds/default.nix)

Config kinds the image accepts, by kind name. A node's config is a set of documents of
these kinds; chalkctl and chalkd validate each against the kind's schema.

The options within each, by their path below `chalkos.kinds`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `<name>.description`{ #chalkoskindsdescription } | string or null | `null` | Sentence that says what a document of the kind is for, which the kind's schema carries as its description. Example: `"The rack the node is mounted in."` |
| `<name>.dir`{ #chalkoskindsdir } | string, read-only | `"/run/chalkos/config/${group}/<kind>"` | Directory on the running node that holds the node's documents of the kind, one JSON file per document. |
| `<name>.get`{ #chalkoskindsget } | function returning string, read-only | a function of `{ name ? null, path ? null, output ? null }` | Builds a command that prints the node's documents of the kind with chalkcfg: every document, one a line, or the one `name` names, such as `rack`. `path`, such as `spec.location`, prints one field and must follow the kind's options, or the evaluation fails and lists the fields where it went wrong. `output` passes `json`, `yaml`, `jsonpath=<expression>` or `go-template=<template>` instead of a path. A document without the field fails the command with status 1. A unit's `ExecStart=` takes the command as it is; systemd expands `$` and `%` there, so a command that holds either needs each written twice. [chalkcfg prints one field](../build/read-config.md#chalkcfg-prints-one-field) gives the path's syntax, its order over attribute sets and the keys it cannot address. |
| `<name>.group`{ #chalkoskindsgroup } | string matching `[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)+` | required | API group of the kind: a DNS name its author controls, as for Kubernetes custom resources. Example: `"bgp.example.org"` |
| `<name>.multiple`{ #chalkoskindsmultiple } | boolean | `false` | Whether a node's config may hold more than one document of the kind. |
| `<name>.rules`{ #chalkoskindsrules } | list of submodule | `[ ]` | Change rules over the node's documents of the kind, CEL expressions that are true for every config the node accepts. `documents` and `oldDocuments` map document names to the documents of the kind in the delivered config and in the running one; `config`, `oldConfig`, `node` and `facts` are as for every rule. A rule that is false refuses the config, or says it takes a reset or a reinstall. Example: `[ { rule = "size(documents) <= 1"; message = "a node is in one rack"; } ]` |
| `<name>.rules.*.description`{ #chalkoskindsrulesdescription } | string or null | `null` | One sentence on what the rule guards, which the reference pages show and which names the rule when it cannot be evaluated or refuses without a message. Example: `"A Peer keeps its AS number."` |
| `<name>.rules.*.message`{ #chalkoskindsrulesmessage } | string or null | `null` | Why a change is refused and what to do instead. |
| `<name>.rules.*.messageExpression`{ #chalkoskindsrulesmessageexpression } | string or null | `null` | CEL expression that yields the message, with the rule's variables; `message` is used when it fails. Example: `"\"the rack moves from \" + oldSelf + \" to \" + self"` |
| `<name>.rules.*.reason`{ #chalkoskindsrulesreason } | string or null | `null` | The reason a refusal by the rule carries to the client, for a refusal a client acts on: `NAME` in the API group of the rule's kind, or `domain/NAME`, NAME in UPPER_SNAKE_CASE. The build refuses another shape. Example: `"ENGINE_CHANGE"` |
| `<name>.rules.*.rule`{ #chalkoskindsrulesrule } | non-empty string | required | CEL expression that is true for every change the node accepts. Example: `"self == oldSelf"` |
| `<name>.rules.*.takes`{ #chalkoskindsrulestakes } | one of `refuse`, `reset`, `reinstall` | `"refuse"` | What a change the rule refuses needs: `refuse` cannot be made, `reset` takes `chalkctl storage reset`, `reinstall` a reinstall of the node. |
| `<name>.spec`{ #chalkoskindsspec } | map of any | `{ }` | Option declarations of the document's `spec`, as under a module's `options`. They are converted into the kind's JSON Schema: an option without a default is required, and `description`, `default` and `example` carry over. A field declares change rules with `chalkosLib.mkOption { …; rules = [ { rule = "self == oldSelf"; message = "…"; } ]; }`, in the shape of `rules`, where `self` is the field's new value and `oldSelf` its value in the running config. `chalkosLib.mkOption`'s `unique` declares values that must not repeat, among the node's documents of the kind or within one list, and its `maxItems` the most items a list holds. |
| `<name>.specRules`{ #chalkoskindsspecrules } | list of submodule | `[ ]` | Change rules of each document's spec, in the shape of `rules`. `self` is the spec of one delivered document and `oldSelf` the spec of the running config's document of the same name, as for a field's rules; `config`, `oldConfig`, `node` and `facts` are as for every rule. A rule here compares the fields of one document, a list with another list among them, at the cost of a loop less than the same rule over `documents`. Its message starts with the kind, the document's name and `spec`. |
| `<name>.specRules.*.description`{ #chalkoskindsspecrulesdescription } | string or null | `null` | One sentence on what the rule guards, which the reference pages show and which names the rule when it cannot be evaluated or refuses without a message. Example: `"A Peer keeps its AS number."` |
| `<name>.specRules.*.message`{ #chalkoskindsspecrulesmessage } | string or null | `null` | Why a change is refused and what to do instead. |
| `<name>.specRules.*.messageExpression`{ #chalkoskindsspecrulesmessageexpression } | string or null | `null` | CEL expression that yields the message, with the rule's variables; `message` is used when it fails. Example: `"\"the rack moves from \" + oldSelf + \" to \" + self"` |
| `<name>.specRules.*.reason`{ #chalkoskindsspecrulesreason } | string or null | `null` | The reason a refusal by the rule carries to the client, for a refusal a client acts on: `NAME` in the API group of the rule's kind, or `domain/NAME`, NAME in UPPER_SNAKE_CASE. The build refuses another shape. Example: `"ENGINE_CHANGE"` |
| `<name>.specRules.*.rule`{ #chalkoskindsspecrulesrule } | non-empty string | required | CEL expression that is true for every change the node accepts. Example: `"self == oldSelf"` |
| `<name>.specRules.*.takes`{ #chalkoskindsspecrulestakes } | one of `refuse`, `reset`, `reinstall` | `"refuse"` | What a change the rule refuses needs: `refuse` cannot be made, `reset` takes `chalkctl storage reset`, `reinstall` a reinstall of the node. |
| `<name>.state`{ #chalkoskindsstate } | submodule or null | `null` | State of the kind's flavor on a node, from which the fields that `chalkosLib.mkOption` marks `fixed = "node"` keep their value: each such field gets the rule <code>facts&#46;&#60;fact&#62; &#61;&#61; null &#124;&#124; self &#61;&#61; oldSelf</code>, whose message names the field. A field marked `fixed = "node"` in a kind without a state fails the evaluation. |
| `<name>.state.description`{ #chalkoskindsstatedescription } | string matching `[^"\\[:cntrl:]]+` | required | What holding the state means, as the generated rules' messages say it after "fixed once"; without quotes, backslashes or line breaks. Example: `"the node holds its materials"` |
| `<name>.state.fact`{ #chalkoskindsstatefact } | string matching `[a-z][A-Za-z0-9]*` | required | Fact of `chalkos.facts` that is null until the node holds the state of the kind's flavor, such as the cluster it joined. Example: `"materials"` |
| `<name>.state.remedy`{ #chalkoskindsstateremedy } | string matching `[^"\\[:cntrl:]]+` | `"reinstall the node"` | What the user does instead of keeping the value, as the generated rules' messages say it after "so keep it, or"; without quotes, backslashes or line breaks. Example: `"reinstall the node into a new cluster"` |
| `<name>.unique`{ #chalkoskindsunique } | list of submodule | `[ ]` | Tuples of the spec's fields that no two of the node's documents of the kind share. chalkctl and chalkd refuse a config in which two documents hold the same values in all of `by`'s fields. A field of `by` is a field name or `{ field; as; }`, where `as` normalises the value before the comparison: `ip`, `cidr`, `host` or `lower`. `hint` ends the refusal with what to do instead. A single field's values, and those of list items, are declared unique with `chalkosLib.mkOption`'s `unique`. Example: `[ { by = [ "from" "to" ]; hint = "give each pair of zones one policy"; } ]` |
| `<name>.unique.*.by`{ #chalkoskindsuniqueby } | non-empty (list of (non-empty string or (submodule))) | required | Fields of the spec whose values together no two documents share. Example: `[ "from" "to" ]` |
| `<name>.unique.*.hint`{ #chalkoskindsuniquehint } | string or null | `null` | What to do instead, which ends the refusal. Example: `"give each pair of zones one policy"` |
| `<name>.version`{ #chalkoskindsversion } | string matching <code>v&#91;0&#45;9&#93;&#43;&#40;&#40;alpha&#124;beta&#41;&#91;0&#45;9&#93;&#43;&#41;&#63;</code> | required | API version of the kind. An incompatible change to the spec is a new version. Example: `"v1alpha1"` |
| `<name>.withheld`{ #chalkoskindswithheld } | boolean | `false` | Whether the node keeps the kind's documents out of the world-readable config below /run/chalkos/config: only the units granted the kind get them, whole, as the credentials `document_<Kind>.<name>.json`, and no output or validator reads them; an effect fires on their changes. A kind whose spec embeds an object of `chalkosLib.types.embeddedObject`, which may be a Secret, must set it. The kind's schema declares it as `withheld` in its `x-chalkos-kind`. |

Example of `<name>.get`:

```nix
config.chalkos.kinds.Rack.get { name = "rack"; path = "spec.location"; }
# "/nix/store/…-chalkcfg-0.1.0/bin/chalkcfg get Rack rack -o 'jsonpath={.spec.location}'"
```

Example of `<name>.spec`:

```nix
{
  asn = lib.mkOption { type = lib.types.ints.u32; description = "Local AS number."; };
}
```

Example of `<name>.specRules`:

```nix
[
  {
    rule = "self.neighbours.all(n, n.address != document(\"Peer\", self.peer).spec.address)";
    message = "a neighbour has the peer's own address; list the peer's neighbours alone";
  }
]
```

### `systemd.services.<name>.chalkos.kinds` { #systemdserviceschalkoskinds }

Type: list of string · Default: `[ ]` · Declared in: [modules/node/runtime/grants.nix](https://github.com/trevex/chalkos/blob/main/modules/node/runtime/grants.nix)

Config kinds the unit reads, by name: attributes of `chalkos.kinds`, or networkd's
`Network`, `NetDev` and `Link`. The documents of a kind of `chalkos.kinds` are in its
`dir`, networkd's below `/run/chalkos/config/networkd.chalkos.dev`, and `chalkcfg` is
on the unit's `PATH`. The values their `secretRef` fields name are the unit's
credentials `secret_<secret>.<key>`. A grant never restarts the unit: an effect of
`chalkos.effects` does. The documents of a withheld kind are not in its `dir` but the
unit's credentials `document_<Kind>.<name>.json`, whole.

Example: `[ "Peer" ]`

## Facts { #facts }

The values a node reads at a delivery, which change rules and effects compare.

### `chalkos.facts` { #chalkosfacts }

Type: map of submodule · Default: `{ }` · Declared in: [modules/node/kinds/facts.nix](https://github.com/trevex/chalkos/blob/main/modules/node/kinds/facts.nix)

Facts about the node that change rules read as `facts.<name>`, each from a file or a
command. chalkd loads a fact when a rule first reads it and keeps it for the delivery: a
file is read once, and a command runs once for each config it reads; chalkctl
runs no rule that reads one.

The options within each, by their path below `chalkos.facts`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `<name>.command`{ #chalkosfactscommand } | list of a program and its arguments, command or package or null | `null` | Program of the image's store and its arguments, as a list or as a string split at white space, that prints the fact as JSON: the program itself or a script that calls it, not a link to a multi-call binary. [Facts](extension-runtime.md#facts) gives what it reads, and [Command fact sandbox](extension-runtime.md#command-fact-sandbox) its limits. Example: `[ "${pkgs.my-tool}/bin/my-tool" "facts" ]` |
| `<name>.fields`{ #chalkosfactsfields } | list of non-empty string | `[ ]` | Keys of the file's JSON object the fact keeps, so rules and their messages see nothing else of the file; empty keeps the whole content, unless `hashOthers` is set. Example: `[ "kind" ]` |
| `<name>.file`{ #chalkosfactsfile } | string or null | `null` | File whose JSON content is the fact: null while the file is missing. A file that cannot be read, or holds no JSON, refuses the delivery. Example: `"/state/acmedb/materials.json"` |
| `<name>.hashOthers`{ #chalkosfactshashothers } | boolean | `false` | Keep the other keys of the file's JSON object too, each as the hex SHA-256 of its value, so rules see whether a value changed but not what it holds, as of a file of private keys. |
| `<name>.inputs`{ #chalkosfactsinputs } | list of `fallbackSecret` | `[ ]` | Delivery inputs the command receives besides the config: `fallbackSecret`, the fallback secret delivered with it. |

## Validators { #validators }

The programs that check a node's documents at each delivery, before the outputs render.

### `chalkos.validators` { #chalkosvalidators }

Type: map of submodule · Default: `{ }` · Declared in: [modules/node/runtime/validators.nix](https://github.com/trevex/chalkos/blob/main/modules/node/runtime/validators.nix)

Programs that check a node's documents for what the kinds' schemas and change rules do not
see, such as what several documents mean together, by a name of the validator's own. chalkd
runs every validator before a delivery changes anything, after the change rules and before
the outputs render, and refuses the delivery when one refuses it or fails. The image checks
its own config with them too, as an upgrade does before it stages the image.
`chalkctl validate` runs only the validators chalkctl links, which a flavor's chalkctl plugin
adds; the others are programs of the image, which the node runs.

The options within each, by their path below `chalkos.validators`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `<name>.inputs`{ #chalkosvalidatorsinputs } | non-empty (list of string) | required | Config kinds, by name as for a grant, whose documents the validator reads. Example: `[ "Peer" ]` |
| `<name>.program`{ #chalkosvalidatorsprogram } | list of a program and its arguments, command, package or chalkosLib.validate value | required | Program of the image's store, with its arguments, that checks the documents of `inputs`; chalkd runs it as `<program> validate <name>`. It refuses a config with a report of refusals on standard output. [Program contract](extension-runtime.md#program-contract) gives its input, the report and its sandbox. `chalkosLib.validate.jq` builds a validator from a jq program, whose output is the report. Example: `chalkosLib.validate.jq ./peers.jq` |

## Outputs { #outputs }

The files a node renders from its documents at each delivery.

### `chalkos.outputs` { #chalkosoutputs }

Type: map of submodule · Default: `{ }` · Declared in: [modules/node/runtime/outputs.nix](https://github.com/trevex/chalkos/blob/main/modules/node/runtime/outputs.nix)

Config files of the node's services, by a name of the output's own, each rendered from
documents by a program of the image's store. chalkd renders and checks every output
before a delivery changes anything, and refuses the delivery when one fails; once the
delivery is stored it swaps the files in, and the effects of `chalkos.effects` that name
a changed output fire. `chalkos-config.service` renders them at boot, before services
start, and fails when one fails.

The options within each, by their path below `chalkos.outputs`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `<name>.check`{ #chalkosoutputscheck } | list of a program and its arguments, command, package or chalkosLib.check value or null | `null` | Program of the image's store, with its arguments, that chalkd runs after the renderer to check the rendered files in `$OUT`; null serves the files as the renderer wrote them. chalkd runs it without a shell, and an exit status other than 0 refuses the delivery before it changes anything, and at boot fails `chalkos-config.service`. `chalkosLib.check.run` and `.each` run a service's own check of its config on the files. [Check environment](extension-runtime.md#check-environment) gives what the program reads and may run. Example: `chalkosLib.check.run [ "${pkgs.bird}/bin/bird" "-p" "-c" "$OUT/bird.conf" ]` |
| `<name>.dir`{ #chalkosoutputsdir } | string | `"/run/chalkos/outputs/<name>"` | Where services read the output's files, a link to the last render. Refer to it as `config.chalkos.outputs.<name>.dir`, so a misspelled name fails the evaluation. [Output directories](extension-runtime.md#output-directories) gives the rules a dir follows. |
| `<name>.group`{ #chalkosoutputsgroup } | string | `"root"` | Group of the output's files and directories. |
| `<name>.inputs`{ #chalkosoutputsinputs } | list of string | `[ ]` | Config kinds, by name as for a grant, whose documents the renderer reads. Example: `[ "Peer" ]` |
| `<name>.mode`{ #chalkosoutputsmode } | string matching `0?[0-7]{3}` | `"0644"` | Mode of the output's files; its directories are 0755. |
| `<name>.render`{ #chalkosoutputsrender } | list of a program and its arguments, command, package or chalkosLib.render value | required | Program of the image's store, with its arguments, that renders the output from the documents of `inputs` into `$OUT`. `chalkosLib.render.template`, `.jq` and `.documents` build the common renderers. [Program contract](extension-runtime.md#program-contract) gives its input, its report of refusals and its sandbox. Example: `chalkosLib.render.template ./bird.conf.tmpl` |
| `<name>.user`{ #chalkosoutputsuser } | string | `"root"` | Owner of the output's files and directories. |

## Effects { #effects }

What a delivery does to units when outputs, documents or facts change.

### `chalkos.effects` { #chalkoseffects }

Type: map of submodule · Default: `{ }` · Declared in: [modules/node/runtime/effects.nix](https://github.com/trevex/chalkos/blob/main/modules/node/runtime/effects.nix)

What a delivery does to the node's services, by a name of the effect's own. Once a
delivery is applied, chalkd takes every effect one of whose `outputs` changed, the
documents of one of whose `kinds` did, or whose `when` holds: it reloads the units
of their `reload`, runs their `run`, restarts the units of their `restart`, and runs the
flavor actions their `chalkd` names. An effect exists only when it is declared.

The options within each, by their path below `chalkos.effects`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `<name>.after`{ #chalkoseffectsafter } | list of non-empty string | `[ ]` | Effects of this image that must succeed before this effect runs when they are due in the same delivery. A prerequisite that has no changes is left alone. A failed prerequisite blocks the effects that depend on it. Example: `[ "networkd" ]` |
| `<name>.chalkd`{ #chalkoseffectschalkd } | string matching `[a-z][a-z0-9-]*:[a-z][a-z0-9-]*` or null | `null` | An action of a flavor on what only the running chalkd holds, as `<flavor>:<action>`, such as one that starts a loop of the flavor's chalkd plugin again. chalkd runs the actions of the due effects once each, after their batch's restarts. The flavor must be the image's. Example: `"acmedb:reload"` |
| `<name>.hint`{ #chalkoseffectshint } | submodule or null | `null` | Why the effect's units may fail to restart, for the delivery's error: when a unit of `restart` fails, chalkd fails the delivery as a failed precondition that names `text` and the content of `file`, rather than systemctl's error alone. |
| `<name>.hint.file`{ #chalkoseffectshintfile } | path or null | `null` | A file whose text follows `text`; the hint is shown only while the file holds text. |
| `<name>.hint.text`{ #chalkoseffectshinttext } | non-empty string | required | What the delivery's error says after the units' failure. |
| `<name>.kinds`{ #chalkoseffectskinds } | list of string | `[ ]` | Config kinds, by name as for a grant. The effect fires when the documents of one of them changed: one was added, removed or changed, or a value of a Secret one of them references changed. A service that reads its kinds' documents when it starts needs no output in between. Example: `[ "Peer" ]` |
| `<name>.outputs`{ #chalkoseffectsoutputs } | list of string | `[ ]` | Names of outputs of `chalkos.outputs`. The effect fires when one of them changed: when the hash of its files differs from the one before the delivery, or the values of the Secrets its input documents reference do, so a rotated password fires the effect even though the rendered files stay the same. Example: `[ "bird-conf" ]` |
| `<name>.reload`{ #chalkoseffectsreload } | list of string | `[ ]` | Units to `systemctl reload`, by their full names, before the restarts in the same batch. A failed unit is restarted instead, as systemd reloads no failed unit. Example: `[ "systemd-networkd.service" ]` |
| `<name>.restart`{ #chalkoseffectsrestart } | list of string | `[ ]` | Units the effect restarts, by their full names; a unit that does not run stays stopped unless the effect sets `start`. [The config pipeline](../how-it-works/node/config-pipeline.md#chalkd-takes-the-due-effects-in-one-order) gives the order of the actions of every due effect. Example: `[ "bird.service" ]` |
| `<name>.run`{ #chalkoseffectsrun } | list of a program and its arguments, command or package or null | `null` | Program and its arguments the effect runs after the reloads and before the restarts in its batch, as a list or as a string split at white space. chalkd runs it without a shell; the program is a bare program name of chalkd's PATH, or an absolute path in the image's store. chalkd runs it whether or not any unit runs, and a command that fails fails the delivery, so one that talks to a service that may be stopped checks first that the service runs. Example: `[ "chronyc" "reload" "sources" ]` |
| `<name>.start`{ #chalkoseffectsstart } | boolean | `false` | Start the units of `restart` that do not run, with `systemctl restart` instead of `try-restart`, as for a unit whose condition only the delivery meets. |
| `<name>.waitFor`{ #chalkoseffectswaitfor } | submodule or null | `null` | An optional readiness probe run before this effect, even when its prerequisites are unchanged. |
| `<name>.waitFor.argv`{ #chalkoseffectswaitforargv } | non-empty (list of non-empty string) | required | Executable from the image's store and its arguments. This read-only probe runs on the node after the due prerequisites succeed. Exit 0 when ready, 75 to retry, or another nonzero status to fail the effect. An attempt that runs longer than 2 seconds is stopped and counts as a retry. |
| `<name>.waitFor.description`{ #chalkoseffectswaitfordescription } | non-empty string | required | The runtime condition this effect needs, shown in plans and errors. |
| `<name>.waitFor.timeoutSeconds`{ #chalkoseffectswaitfortimeoutseconds } | integer between 1 and 60 (both inclusive) | `15` | Maximum time to wait for the condition, in seconds. |
| `<name>.when`{ #chalkoseffectswhen } | non-empty string or null | `null` | CEL expression that is true when a delivery takes the effect, for a trigger that no output renders; the effect fires when `when` holds, one of `outputs` changed or the documents of one of `kinds` did. [Effect conditions](extension-runtime.md#effect-condition-variables) gives the variables it reads. Example: `"facts.share != oldFacts.share"` |

## Diagnostics { #diagnostics }

The read-only commands a client of the node API runs on a node with chalkctl node diag.

### `chalkos.diagnostics` { #chalkosdiagnostics }

Type: map of submodule · Default: `{ }` · Declared in: [modules/node/diagnostics.nix](https://github.com/trevex/chalkos/blob/main/modules/node/diagnostics.nix)

Read-only commands of the image that a client of the node API runs with
`chalkctl node diag`, by names of the form `[a-z][a-z0-9-]*`. chalkd checks the caller's
role and each argument against its parameter's type, then runs the command as a transient
systemd unit, in the host's network or in the network namespace that `networkNamespace`
names. The unit runs under a dynamic user, without new privileges, with only the
`capabilities` and `groups` given. It sees a read-only file system with a private `/tmp`,
without STATE, `/var/lib`, what chalkd and the image's flavor keep below `/run/chalkos`, or
the services' credentials, and runs for at most `timeout`. chalkd sends at most 1 MiB of what
the command prints. Every image declares the base diagnostics, whose names are taken.

The options within each, by their path below `chalkos.diagnostics`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `<name>.capabilities`{ #chalkosdiagnosticscapabilities } | list of string matching `CAP_[A-Z_]+` | `[ ]` | Capabilities of the run's process, as its bounding and ambient sets; it has no other. Only a diagnostic of the admin role takes one that reaches past the sandbox: `CAP_DAC_OVERRIDE`, `CAP_DAC_READ_SEARCH`, `CAP_SYS_ADMIN`, `CAP_SYS_PTRACE`, `CAP_SYS_RAWIO`, `CAP_SYS_MODULE`, `CAP_SETUID`, `CAP_SETGID`, `CAP_SETPCAP`, `CAP_BPF` or `CAP_MKNOD`. Example: `[ "CAP_NET_RAW" ]` |
| `<name>.command`{ #chalkosdiagnosticscommand } | non-empty (list of string) | required | The command chalkd runs, as a list of arguments that no shell reads. The first is a program of the image's store. `{<parameter>}` in an argument becomes the parameter's value within that argument alone, and an argument that names an optional parameter a call leaves out is dropped. Every placeholder names a parameter, and every parameter has a placeholder. Example: `[ "${pkgs.iproute2}/bin/ip" "-json" "route" "get" "{address}" ]` |
| `<name>.description`{ #chalkosdiagnosticsdescription } | non-empty string | required | One sentence on what the diagnostic shows, which `chalkctl node diag` lists. Example: `"The route the kernel takes to an address."` |
| `<name>.groups`{ #chalkosdiagnosticsgroups } | list of non-empty string | `[ ]` | Groups of the image the run's process belongs to, as for a daemon's control socket. Example: `[ "bird" ]` |
| `<name>.networkNamespace`{ #chalkosdiagnosticsnetworknamespace } | string matching <code>&#40;&#91;A&#45;Za&#45;z0&#45;9&#95;&#93;&#124;&#91;&#123;&#93;&#40;&#91;a&#45;z&#93;&#91;a&#45;z0&#45;9&#45;&#93;&#42;&#41;&#91;&#125;&#93;&#41;&#40;&#91;A&#45;Za&#45;z0&#45;9&#95;&#46;&#45;&#93;&#124;&#91;&#123;&#93;&#40;&#91;a&#45;z&#93;&#91;a&#45;z0&#45;9&#45;&#93;&#42;&#41;&#91;&#125;&#93;&#41;&#42;</code> or null | `null` | Network namespace the run joins, by its name below `/run/netns`, which may name parameters as `command` does, but none `optional`; null runs it in the host's network. The name holds letters, digits, `_`, `.` and `-`, starts with neither `.` nor `-`, and is 255 characters at most, each parameter counting as one at build. chalkd refuses a call whose values break these rules, and fails one whose namespace does not exist before the command runs. Example: `"blue-{name}"` |
| `<name>.parameters`{ #chalkosdiagnosticsparameters } | map of submodule | `{ }` | The values a call passes, by names of the form `[a-z][a-z0-9-]*`. |
| `<name>.parameters.<name>.default`{ #chalkosdiagnosticsparametersdefault } | non-empty string or null | `null` | Value the parameter takes when a call leaves it out, of the parameter's type; null for none. A parameter with a default is not `optional` as well. Example: `"main"` |
| `<name>.parameters.<name>.description`{ #chalkosdiagnosticsparametersdescription } | non-empty string | required | One sentence on the value, which `chalkctl node diag` lists. Example: `"IPv4 or IPv6 address."` |
| `<name>.parameters.<name>.max`{ #chalkosdiagnosticsparametersmax } | integer or null | `null` | Greatest value of an `int` parameter; null for none. |
| `<name>.parameters.<name>.min`{ #chalkosdiagnosticsparametersmin } | integer or null | `null` | Least value of an `int` parameter; null for none. |
| `<name>.parameters.<name>.optional`{ #chalkosdiagnosticsparametersoptional } | boolean | `false` | Whether a call may leave the parameter out, which drops every argument of `command` that names it. |
| `<name>.parameters.<name>.regex`{ #chalkosdiagnosticsparametersregex } | non-empty string or null | `null` | Regular expression in Go's RE2 syntax, from `^` to `$`, that the value of a `pattern` parameter matches whole. Example: `"^[a-z0-9]+$"` |
| `<name>.parameters.<name>.type`{ #chalkosdiagnosticsparameterstype } | one of `address`, `prefix`, `hostname`, `interface`, `int`, `enum`, `pattern` | required | What the value is. chalkd refuses a value of another type, and passes the command its canonical form: `address` is an IPv4 or IPv6 address, with a zone for a link-local one; `prefix` an address with a prefix length; `hostname` a DNS name, which the command gets fully qualified, with a trailing dot; `interface` a network interface's name; `int` a decimal integer from `min` to `max`; `enum` one of `values`; `pattern` a string that `regex` matches whole. chalkd refuses any value that starts with `-` or holds a control character. Example: `"address"` |
| `<name>.parameters.<name>.values`{ #chalkosdiagnosticsparametersvalues } | list of non-empty string | `[ ]` | Values of an `enum` parameter. Example: `[ "inet" "inet6" ]` |
| `<name>.role`{ #chalkosdiagnosticsrole } | one of `reader`, `operator`, `admin` | `"operator"` | Least client role that runs the diagnostic, which chalkd checks on top of the reader role that RunDiagnostic needs. |
| `<name>.timeout`{ #chalkosdiagnosticstimeout } | string matching `[1-9][0-9]*[sm]` | `"30s"` | How long a run may take, in seconds or minutes, from `1s` to `10m`; systemd stops the run then. Example: `"10s"` |

## Orchestration { #orchestration }

The hooks of the image's flavor, those chalkd itself calls, and its orchestration descriptor, which fleet tools upgrade and reconfigure its nodes by.

### `chalkos.hooks` { #chalkoshooks }

Type: map of submodule · Default: `{ }` · Declared in: [modules/node/orchestration.nix](https://github.com/trevex/chalkos/blob/main/modules/node/orchestration.nix)

The hooks of the image's flavor by name: programs built with `pkg/hook`, or the built-in
hooks of chalkd's plugin for the flavor. Their argument and facts schemas, effects and
reasons come from each program's Describe when the image builds. A hook program runs in a
transient unit with `sandbox` on top of chalkd's floor: no capabilities, no devices, a
private /tmp and STATE hidden; the sandbox widens it, as with `CapabilityBoundingSet`,
`DeviceAllow`, `PrivateTmp = false` or `BindReadOnlyPaths` of a path below STATE.

The options within each, by their path below `chalkos.hooks`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `<name>.builtin`{ #chalkoshooksbuiltin } | boolean | `false` | Whether the hook is a built-in hook of chalkd's plugin for the image's flavor. |
| `<name>.materials`{ #chalkoshooksmaterials } | list of string | `[ ]` | Materials of `chalkos.secrets`, and `node` for the node's own certificate and key, that the hook program gets as its credentials `material_<material>.<file>`, as a unit of `chalkos.secrets.grantTo` does. chalkd copies them for the hook when it runs it. Example: `[ "etcdCA" "node" ]` |
| `<name>.on`{ #chalkoshookson } | function returning function returning attribute set, read-only | — | `hooks.<name>.on <where> <step>` is a step that calls this hook. |
| `<name>.program`{ #chalkoshooksprogram } | list of a program and its arguments, command or package or null | `null` | The hook program, built with pkg/hook, which serves every hook of its Describe. |
| `<name>.role`{ #chalkoshooksrole } | one of `reader`, `operator`, `admin`, `node` | `"operator"` | The role a caller of the hook needs; `node` is the other nodes' of the cluster, which the hook learns from the call's `peer`. |
| `<name>.sandbox`{ #chalkoshookssandbox } | map of boolean or signed integer or string or list of string | `{ CapabilityBoundingSet = [ "" ]; ExecPaths = [ "/nix/store" ]; LockPersonality = true; MemoryDenyWriteExecute = true; NoExecPaths = [ "/" ]; NoNewPrivileges = true; PrivateDevices = true; PrivateTmp = true; ProtectClock = true; ProtectControlGroups = true; ProtectHome = true; ProtectHostname = true; ProtectKernelLogs = true; ProtectKernelModules = true; ProtectKernelTunables = true; ProtectSystem = "strict"; RestrictAddressFamilies = [ "AF_UNIX" ]; RestrictNamespaces = true; RestrictRealtime = true; RestrictSUIDSGID = true; SystemCallArchitectures = "native"; SystemCallFilter = [ "@system-service" ]; }` | The program's systemd service settings, on top of chalkd's floor for hooks. |

### `chalkos.nodeHooks.deliveryCheck` { #chalkosnodehooksdeliverycheck }

Type: attribute set or null · Default: `null` · Declared in: [modules/node/orchestration.nix](https://github.com/trevex/chalkos/blob/main/modules/node/orchestration.nix)

The hook of `chalkos.hooks` that chalkd calls before a delivery changes the node: config,
materials or trust delivered to the running image, config for a staged or upgraded image,
run from that image's store, and an install. The hook is a delivery check, as
`hook.DeliveryCheck` builds one: it reads alone, takes the delivery as its arguments and runs
2 minutes at most. `RESULT_OK` lets the delivery go on, `RESULT_DENIED` refuses it with the
hook's reason, and `RESULT_RETRY` refuses it as busy (`chalkos.dev/DELIVERY_BUSY`), which
chalkctl delivers again after the delay. A hook that fails refuses the delivery too.

Example: `config.chalkos.hooks.check-delivery`

### `chalkos.orchestration` { #chalkosorchestration }

Type: submodule or null · Default: `null` · Declared in: [modules/node/orchestration.nix](https://github.com/trevex/chalkos/blob/main/modules/node/orchestration.nix)

The flavor's orchestration descriptor: its roles, waves, health, phases, constraints,
consistency rules, flags, plan hook and rotations, checked against `chalkos.hooks` when the image
builds. Null for a flavor whose nodes the engine orchestrates without one.

The options within each, by their path below `chalkos.orchestration`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `bootstrap`{ #chalkosorchestrationbootstrap } | submodule or null | `null` | How a cluster that the secrets file does not record as initialized is initialized on one node; it goes with `join`. |
| `bootstrap.actions`{ #chalkosorchestrationbootstrapactions } | list of submodule or (attribute set) convertible to it | `[ ]` | The hooks that initialize the cluster on that node. |
| `bootstrap.actions.*.args`{ #chalkosorchestrationbootstrapactionsargs } | map of CEL expression, as chalkosLib.cel "…" gives it or CEL expression or a bool, integer, string, list or attribute set | `{ }` | The hook's arguments by name: CEL, or a Nix value, which the hook gets as it is. |
| `bootstrap.actions.*.completion`{ #chalkosorchestrationbootstrapactionscompletion } | boolean | `false` | Whether an afterReboot action runs also after a run stopped or failed. |
| `bootstrap.actions.*.disruptive`{ #chalkosorchestrationbootstrapactionsdisruptive } | submodule or null | `null` | The condition under which a gate passes only with --allow-disruption, and why. |
| `bootstrap.actions.*.disruptive.reason`{ #chalkosorchestrationbootstrapactionsdisruptivereason } | CEL expression, as chalkosLib.cel "…" gives it | required | Why, CEL that gives a string. |
| `bootstrap.actions.*.disruptive.when`{ #chalkosorchestrationbootstrapactionsdisruptivewhen } | CEL expression, as chalkosLib.cel "…" gives it | required | When the gate disrupts, and passes only with --allow-disruption. |
| `bootstrap.actions.*.done`{ #chalkosorchestrationbootstrapactionsdone } | list of string | `[ ]` | Reasons a DENIED answer counts as OK with. |
| `bootstrap.actions.*.hook`{ #chalkosorchestrationbootstrapactionshook } | string | required | The hook the step calls, which `chalkos.hooks.<name>.on` sets. |
| `bootstrap.actions.*.maxParallel`{ #chalkosorchestrationbootstrapactionsmaxparallel } | integer of at least 1 | `1` | How many calls of an `on.each` step run at once. |
| `bootstrap.actions.*.on`{ #chalkosorchestrationbootstrapactionson } | value "target" (singular enum) or chalkosLib.on.anyOf or chalkosLib.on.each of a CEL expression or null | `null` | Where the step runs: `chalkosLib.on.target`, `on.anyOf` or `on.each` of a CEL expression; a node health hook runs on the booting node and takes none. |
| `bootstrap.actions.*.when`{ #chalkosorchestrationbootstrapactionswhen } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | The targets the step runs for; every target when null. |
| `bootstrap.clusterId`{ #chalkosorchestrationbootstrapclusterid } | CEL expression, as chalkosLib.cel "…" gives it | required | CEL over `steps`, each action's answer by hook, that gives the cluster's ID, which the secrets file records. |
| `bootstrap.clusterIdOf`{ #chalkosorchestrationbootstrapclusteridof } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | CEL over a running `node` that gives the ID of the cluster it runs, which chalkctl compares with the recorded one. |
| `bootstrap.done`{ #chalkosorchestrationbootstrapdone } | list of string | `[ ]` | Reasons a DENIED answer of an action counts as a cluster initialized already with. |
| `bootstrap.select`{ #chalkosorchestrationbootstrapselect } | CEL expression, as chalkosLib.cel "…" gives it | required | The nodes that may bootstrap the cluster; the first of them by name does. |
| `changes`{ #chalkosorchestrationchanges } | map of CEL expression, as chalkosLib.cel "…" gives it | `{ }` | Fields over the running and desired config and image, `change.<flavor>.<name>`. |
| `commands.names`{ #chalkosorchestrationcommandsnames } | list of string | `[ ]` | The flavor's chalkctl commands: the first name is canonical, the others aliases, as `[ "acmedb" "adb" ]`. Each runs the flavor's operations, as `chalkctl adb rebalance`. A name of a chalkctl command fails the image's build. |
| `consistency`{ #chalkosorchestrationconsistency } | list of submodule | `[ ]` | Rules over every node's desired documents of a cluster. |
| `consistency.*.message`{ #chalkosorchestrationconsistencymessage } | CEL expression, as chalkosLib.cel "…" gives it | required | CEL that gives the message of a run the rule refuses. |
| `consistency.*.name`{ #chalkosorchestrationconsistencyname } | string | required | The rule's name. |
| `consistency.*.rule`{ #chalkosorchestrationconsistencyrule } | CEL expression, as chalkosLib.cel "…" gives it | required | CEL that must hold. |
| `constraints`{ #chalkosorchestrationconstraints } | list of submodule | `[ ]` | Rules over `cluster.nodes[i].after`, checked before a run and before each stage. |
| `constraints.*.message`{ #chalkosorchestrationconstraintsmessage } | CEL expression, as chalkosLib.cel "…" gives it | required | CEL that gives the message of a run the rule refuses. |
| `constraints.*.name`{ #chalkosorchestrationconstraintsname } | string | required | The rule's name. |
| `constraints.*.rule`{ #chalkosorchestrationconstraintsrule } | CEL expression, as chalkosLib.cel "…" gives it | required | CEL that must hold. |
| `coordinator`{ #chalkosorchestrationcoordinator } | string or null | `null` | The role the engine treats as coordinator; `coordinator` when null. |
| `facts`{ #chalkosorchestrationfacts } | attribute set or null | `null` | The hook whose facts are `node.status.<flavor>`, polled on each node once per engine step. |
| `flags`{ #chalkosorchestrationflags } | map of submodule | `{ }` | Run flags, set with `--set <flavor>.<name>=<value>`. |
| `flags.<name>.default`{ #chalkosorchestrationflagsdefault } | boolean or signed integer or string | required | The flag's value without --set. |
| `flags.<name>.help`{ #chalkosorchestrationflagshelp } | string | required | What the flag does. |
| `flags.<name>.type`{ #chalkosorchestrationflagstype } | one of `bool`, `int`, `string` | required | The flag's type. |
| `health`{ #chalkosorchestrationhealth } | submodule or null | `null` | How the engine judges a node's boot and the cluster. |
| `health.cluster`{ #chalkosorchestrationhealthcluster } | list of submodule or (attribute set) convertible to it | `[ ]` | Hooks whose facts `expect` reads. |
| `health.cluster.*.args`{ #chalkosorchestrationhealthclusterargs } | map of CEL expression, as chalkosLib.cel "…" gives it or CEL expression or a bool, integer, string, list or attribute set | `{ }` | The hook's arguments by name: CEL, or a Nix value, which the hook gets as it is. |
| `health.cluster.*.completion`{ #chalkosorchestrationhealthclustercompletion } | boolean | `false` | Whether an afterReboot action runs also after a run stopped or failed. |
| `health.cluster.*.disruptive`{ #chalkosorchestrationhealthclusterdisruptive } | submodule or null | `null` | The condition under which a gate passes only with --allow-disruption, and why. |
| `health.cluster.*.disruptive.reason`{ #chalkosorchestrationhealthclusterdisruptivereason } | CEL expression, as chalkosLib.cel "…" gives it | required | Why, CEL that gives a string. |
| `health.cluster.*.disruptive.when`{ #chalkosorchestrationhealthclusterdisruptivewhen } | CEL expression, as chalkosLib.cel "…" gives it | required | When the gate disrupts, and passes only with --allow-disruption. |
| `health.cluster.*.done`{ #chalkosorchestrationhealthclusterdone } | list of string | `[ ]` | Reasons a DENIED answer counts as OK with. |
| `health.cluster.*.hook`{ #chalkosorchestrationhealthclusterhook } | string | required | The hook the step calls, which `chalkos.hooks.<name>.on` sets. |
| `health.cluster.*.maxParallel`{ #chalkosorchestrationhealthclustermaxparallel } | integer of at least 1 | `1` | How many calls of an `on.each` step run at once. |
| `health.cluster.*.on`{ #chalkosorchestrationhealthclusteron } | value "target" (singular enum) or chalkosLib.on.anyOf or chalkosLib.on.each of a CEL expression or null | `null` | Where the step runs: `chalkosLib.on.target`, `on.anyOf` or `on.each` of a CEL expression; a node health hook runs on the booting node and takes none. |
| `health.cluster.*.when`{ #chalkosorchestrationhealthclusterwhen } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | The targets the step runs for; every target when null. |
| `health.expect`{ #chalkosorchestrationhealthexpect } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | CEL over the cluster hooks' facts that holds for a healthy cluster. |
| `health.interval`{ #chalkosorchestrationhealthinterval } | duration such as 10s, 2m or 1h or null | `null` | How often cluster health is polled. |
| `health.node`{ #chalkosorchestrationhealthnode } | list of submodule or (attribute set) convertible to it | `[ ]` | Hooks chalkd runs on the booting node in its boot health check. |
| `health.node.*.args`{ #chalkosorchestrationhealthnodeargs } | map of CEL expression, as chalkosLib.cel "…" gives it or CEL expression or a bool, integer, string, list or attribute set | `{ }` | The hook's arguments by name: CEL, or a Nix value, which the hook gets as it is. |
| `health.node.*.completion`{ #chalkosorchestrationhealthnodecompletion } | boolean | `false` | Whether an afterReboot action runs also after a run stopped or failed. |
| `health.node.*.disruptive`{ #chalkosorchestrationhealthnodedisruptive } | submodule or null | `null` | The condition under which a gate passes only with --allow-disruption, and why. |
| `health.node.*.disruptive.reason`{ #chalkosorchestrationhealthnodedisruptivereason } | CEL expression, as chalkosLib.cel "…" gives it | required | Why, CEL that gives a string. |
| `health.node.*.disruptive.when`{ #chalkosorchestrationhealthnodedisruptivewhen } | CEL expression, as chalkosLib.cel "…" gives it | required | When the gate disrupts, and passes only with --allow-disruption. |
| `health.node.*.done`{ #chalkosorchestrationhealthnodedone } | list of string | `[ ]` | Reasons a DENIED answer counts as OK with. |
| `health.node.*.hook`{ #chalkosorchestrationhealthnodehook } | string | required | The hook the step calls, which `chalkos.hooks.<name>.on` sets. |
| `health.node.*.maxParallel`{ #chalkosorchestrationhealthnodemaxparallel } | integer of at least 1 | `1` | How many calls of an `on.each` step run at once. |
| `health.node.*.on`{ #chalkosorchestrationhealthnodeon } | value "target" (singular enum) or chalkosLib.on.anyOf or chalkosLib.on.each of a CEL expression or null | `null` | Where the step runs: `chalkosLib.on.target`, `on.anyOf` or `on.each` of a CEL expression; a node health hook runs on the booting node and takes none. |
| `health.node.*.when`{ #chalkosorchestrationhealthnodewhen } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | The targets the step runs for; every target when null. |
| `health.settle`{ #chalkosorchestrationhealthsettle } | duration such as 10s, 2m or 1h or null | `null` | How long the cluster stays healthy before a run goes on. |
| `health.tolerate.maxUnhealthyNodes`{ #chalkosorchestrationhealthtoleratemaxunhealthynodes } | integer of at least 0 or null | `null` | How many unhealthy nodes outside the current wave do not pause the run. |
| `holdNote`{ #chalkosorchestrationholdnote } | string or null | `null` | How a held member stays, as `cordoned`. |
| `join`{ #chalkosorchestrationjoin } | submodule or null | `null` | How nodes join an initialized cluster, in waves, each released its materials; it goes with `bootstrap`. |
| `join.countsForQuorum`{ #chalkosorchestrationjoincountsforquorum } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | CEL over `node` and `role`: whether a joining node counts for quorum. |
| `join.endpoints`{ #chalkosorchestrationjoinendpoints } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | CEL over `cluster` that gives the names of the Endpoint documents that must answer before a wave's materials go out. |
| `join.expectDegraded`{ #chalkosorchestrationjoinexpectdegraded } | submodule or null | `null` | The degradation a join causes. |
| `join.expectDegraded.for`{ #chalkosorchestrationjoinexpectdegradedfor } | duration such as 10s, 2m or 1h | required | For how long. |
| `join.expectDegraded.when`{ #chalkosorchestrationjoinexpectdegradedwhen } | CEL expression, as chalkosLib.cel "…" gives it | required | The cluster health results a join does not pause for. |
| `join.joined`{ #chalkosorchestrationjoinjoined } | CEL expression, as chalkosLib.cel "…" gives it | required | CEL over `node` and `role` that holds once a node joined. |
| `join.order`{ #chalkosorchestrationjoinorder } | list of submodule | `[ ]` | The waves in which nodes join, as `order`'s. |
| `join.order.*.maxParallel`{ #chalkosorchestrationjoinordermaxparallel } | integer of at least 1 or null | `null` | How many of the wave's nodes change at once; the run's --max-unavailable when null. |
| `join.order.*.select`{ #chalkosorchestrationjoinorderselect } | CEL expression, as chalkosLib.cel "…" gives it | required | The nodes of the wave that no earlier wave took. |
| `join.order.*.when`{ #chalkosorchestrationjoinorderwhen } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | CEL over change; the wave is skipped for a run it does not hold for. |
| `join.timeout`{ #chalkosorchestrationjointimeout } | duration such as 10s, 2m or 1h or null | `null` | How long a node has to join; 20m when null. |
| `maxNodes`{ #chalkosorchestrationmaxnodes } | integer of at least 1 or null | `null` | The cluster size expressions' cost estimates assume; 100 when null. |
| `member`{ #chalkosorchestrationmember } | string or null | `null` | The role the engine treats as member; `member` when null. |
| `messages.noCoordinator`{ #chalkosorchestrationmessagesnocoordinator } | string or null | `null` | The error of a run that must hold a member through a coordinator the cluster lacks; %s is the member. |
| `operations`{ #chalkosorchestrationoperations } | map of attribute set | `{ }` | The flavor's operations by name, each a subcommand of its commands, as `chalkosLib.operation` gives it: its help, arguments and steps, checked when the image builds. |
| `order`{ #chalkosorchestrationorder } | list of submodule | `[ ]` | The waves of a run, in order. |
| `order.*.maxParallel`{ #chalkosorchestrationordermaxparallel } | integer of at least 1 or null | `null` | How many of the wave's nodes change at once; the run's --max-unavailable when null. |
| `order.*.select`{ #chalkosorchestrationorderselect } | CEL expression, as chalkosLib.cel "…" gives it | required | The nodes of the wave that no earlier wave took. |
| `order.*.when`{ #chalkosorchestrationorderwhen } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | CEL over change; the wave is skipped for a run it does not hold for. |
| `phases`{ #chalkosorchestrationphases } | map of submodule | `{ }` | The phases by name: beforeReboot, ready, afterReboot, beforeDelivery and delivered; remove, which `chalkctl node remove` runs, and revoke, which runs for each revocation with `entry`, have actions alone. |
| `phases.<name>.actions`{ #chalkosorchestrationphasesactions } | list of submodule or (attribute set) convertible to it | `[ ]` | Hooks the phase runs after its gates. |
| `phases.<name>.actions.*.args`{ #chalkosorchestrationphasesactionsargs } | map of CEL expression, as chalkosLib.cel "…" gives it or CEL expression or a bool, integer, string, list or attribute set | `{ }` | The hook's arguments by name: CEL, or a Nix value, which the hook gets as it is. |
| `phases.<name>.actions.*.completion`{ #chalkosorchestrationphasesactionscompletion } | boolean | `false` | Whether an afterReboot action runs also after a run stopped or failed. |
| `phases.<name>.actions.*.disruptive`{ #chalkosorchestrationphasesactionsdisruptive } | submodule or null | `null` | The condition under which a gate passes only with --allow-disruption, and why. |
| `phases.<name>.actions.*.disruptive.reason`{ #chalkosorchestrationphasesactionsdisruptivereason } | CEL expression, as chalkosLib.cel "…" gives it | required | Why, CEL that gives a string. |
| `phases.<name>.actions.*.disruptive.when`{ #chalkosorchestrationphasesactionsdisruptivewhen } | CEL expression, as chalkosLib.cel "…" gives it | required | When the gate disrupts, and passes only with --allow-disruption. |
| `phases.<name>.actions.*.done`{ #chalkosorchestrationphasesactionsdone } | list of string | `[ ]` | Reasons a DENIED answer counts as OK with. |
| `phases.<name>.actions.*.hook`{ #chalkosorchestrationphasesactionshook } | string | required | The hook the step calls, which `chalkos.hooks.<name>.on` sets. |
| `phases.<name>.actions.*.maxParallel`{ #chalkosorchestrationphasesactionsmaxparallel } | integer of at least 1 | `1` | How many calls of an `on.each` step run at once. |
| `phases.<name>.actions.*.on`{ #chalkosorchestrationphasesactionson } | value "target" (singular enum) or chalkosLib.on.anyOf or chalkosLib.on.each of a CEL expression or null | `null` | Where the step runs: `chalkosLib.on.target`, `on.anyOf` or `on.each` of a CEL expression; a node health hook runs on the booting node and takes none. |
| `phases.<name>.actions.*.when`{ #chalkosorchestrationphasesactionswhen } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | The targets the step runs for; every target when null. |
| `phases.<name>.expectDegraded`{ #chalkosorchestrationphasesexpectdegraded } | submodule or null | `null` | The degradation the phase causes. |
| `phases.<name>.expectDegraded.for`{ #chalkosorchestrationphasesexpectdegradedfor } | duration such as 10s, 2m or 1h | required | For how long from the phase's start to the end of the node's settle. |
| `phases.<name>.expectDegraded.when`{ #chalkosorchestrationphasesexpectdegradedwhen } | CEL expression, as chalkosLib.cel "…" gives it | required | The cluster health results that do not pause the run. |
| `phases.<name>.gates`{ #chalkosorchestrationphasesgates } | list of submodule or (attribute set) convertible to it | `[ ]` | Read hooks that must answer OK before the phase goes on. |
| `phases.<name>.gates.*.args`{ #chalkosorchestrationphasesgatesargs } | map of CEL expression, as chalkosLib.cel "…" gives it or CEL expression or a bool, integer, string, list or attribute set | `{ }` | The hook's arguments by name: CEL, or a Nix value, which the hook gets as it is. |
| `phases.<name>.gates.*.completion`{ #chalkosorchestrationphasesgatescompletion } | boolean | `false` | Whether an afterReboot action runs also after a run stopped or failed. |
| `phases.<name>.gates.*.disruptive`{ #chalkosorchestrationphasesgatesdisruptive } | submodule or null | `null` | The condition under which a gate passes only with --allow-disruption, and why. |
| `phases.<name>.gates.*.disruptive.reason`{ #chalkosorchestrationphasesgatesdisruptivereason } | CEL expression, as chalkosLib.cel "…" gives it | required | Why, CEL that gives a string. |
| `phases.<name>.gates.*.disruptive.when`{ #chalkosorchestrationphasesgatesdisruptivewhen } | CEL expression, as chalkosLib.cel "…" gives it | required | When the gate disrupts, and passes only with --allow-disruption. |
| `phases.<name>.gates.*.done`{ #chalkosorchestrationphasesgatesdone } | list of string | `[ ]` | Reasons a DENIED answer counts as OK with. |
| `phases.<name>.gates.*.hook`{ #chalkosorchestrationphasesgateshook } | string | required | The hook the step calls, which `chalkos.hooks.<name>.on` sets. |
| `phases.<name>.gates.*.maxParallel`{ #chalkosorchestrationphasesgatesmaxparallel } | integer of at least 1 | `1` | How many calls of an `on.each` step run at once. |
| `phases.<name>.gates.*.on`{ #chalkosorchestrationphasesgateson } | value "target" (singular enum) or chalkosLib.on.anyOf or chalkosLib.on.each of a CEL expression or null | `null` | Where the step runs: `chalkosLib.on.target`, `on.anyOf` or `on.each` of a CEL expression; a node health hook runs on the booting node and takes none. |
| `phases.<name>.gates.*.when`{ #chalkosorchestrationphasesgateswhen } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | The targets the step runs for; every target when null. |
| `phases.<name>.onTimeout`{ #chalkosorchestrationphasesontimeout } | one of `pause`, `fail` or null | `null` | What a timeout does: pause the run or fail the node; fail when null. Only beforeReboot and beforeDelivery pause. |
| `phases.<name>.timeout`{ #chalkosorchestrationphasestimeout } | duration such as 10s, 2m or 1h or null | `null` | How long the phase's gates are retried. |
| `plan`{ #chalkosorchestrationplan } | attribute set or null | `null` | The hook that splits a change into stages. |
| `roles`{ #chalkosorchestrationroles } | map of CEL expression, as chalkosLib.cel "…" gives it | `{ }` | A node's roles: the names whose expression holds for it. |
| `rotations`{ #chalkosorchestrationrotations } | map of submodule | `{ }` | What the rotations of the flavor's materials do, by the material or group of `chalkos.secrets` that `chalkctl rotate` names. A material or group without an entry rotates generically: each holder gets its materials in every phase, without a pause. |
| `rotations.<name>.before`{ #chalkosorchestrationrotationsbefore } | submodule or (attribute set) convertible to it or null | `null` | A read hook that must answer OK on a node before its turn. |
| `rotations.<name>.before.args`{ #chalkosorchestrationrotationsbeforeargs } | map of CEL expression, as chalkosLib.cel "…" gives it or CEL expression or a bool, integer, string, list or attribute set | `{ }` | The hook's arguments by name: CEL, or a Nix value, which the hook gets as it is. |
| `rotations.<name>.before.completion`{ #chalkosorchestrationrotationsbeforecompletion } | boolean | `false` | Whether an afterReboot action runs also after a run stopped or failed. |
| `rotations.<name>.before.disruptive`{ #chalkosorchestrationrotationsbeforedisruptive } | submodule or null | `null` | The condition under which a gate passes only with --allow-disruption, and why. |
| `rotations.<name>.before.disruptive.reason`{ #chalkosorchestrationrotationsbeforedisruptivereason } | CEL expression, as chalkosLib.cel "…" gives it | required | Why, CEL that gives a string. |
| `rotations.<name>.before.disruptive.when`{ #chalkosorchestrationrotationsbeforedisruptivewhen } | CEL expression, as chalkosLib.cel "…" gives it | required | When the gate disrupts, and passes only with --allow-disruption. |
| `rotations.<name>.before.done`{ #chalkosorchestrationrotationsbeforedone } | list of string | `[ ]` | Reasons a DENIED answer counts as OK with. |
| `rotations.<name>.before.hook`{ #chalkosorchestrationrotationsbeforehook } | string | required | The hook the step calls, which `chalkos.hooks.<name>.on` sets. |
| `rotations.<name>.before.maxParallel`{ #chalkosorchestrationrotationsbeforemaxparallel } | integer of at least 1 | `1` | How many calls of an `on.each` step run at once. |
| `rotations.<name>.before.on`{ #chalkosorchestrationrotationsbeforeon } | value "target" (singular enum) or chalkosLib.on.anyOf or chalkosLib.on.each of a CEL expression or null | `null` | Where the step runs: `chalkosLib.on.target`, `on.anyOf` or `on.each` of a CEL expression; a node health hook runs on the booting node and takes none. |
| `rotations.<name>.before.when`{ #chalkosorchestrationrotationsbeforewhen } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | The targets the step runs for; every target when null. |
| `rotations.<name>.each`{ #chalkosorchestrationrotationseach } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | The nodes that take each phase one at a time, in the order chalkctl passes them; every node when null. |
| `rotations.<name>.finishAfter`{ #chalkosorchestrationrotationsfinishafter } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | CEL over cluster and rotation that gives a duration: the finish waits that long after the switch. It is evaluated at the time of each call. |
| `rotations.<name>.finishGate`{ #chalkosorchestrationrotationsfinishgate } | submodule or (attribute set) convertible to it or null | `null` | A read hook on `on.anyOf` or `on.each` that must answer OK before the finish; RETRY runs `refresh` again, at most once per `--timeout`. |
| `rotations.<name>.finishGate.args`{ #chalkosorchestrationrotationsfinishgateargs } | map of CEL expression, as chalkosLib.cel "…" gives it or CEL expression or a bool, integer, string, list or attribute set | `{ }` | The hook's arguments by name: CEL, or a Nix value, which the hook gets as it is. |
| `rotations.<name>.finishGate.completion`{ #chalkosorchestrationrotationsfinishgatecompletion } | boolean | `false` | Whether an afterReboot action runs also after a run stopped or failed. |
| `rotations.<name>.finishGate.disruptive`{ #chalkosorchestrationrotationsfinishgatedisruptive } | submodule or null | `null` | The condition under which a gate passes only with --allow-disruption, and why. |
| `rotations.<name>.finishGate.disruptive.reason`{ #chalkosorchestrationrotationsfinishgatedisruptivereason } | CEL expression, as chalkosLib.cel "…" gives it | required | Why, CEL that gives a string. |
| `rotations.<name>.finishGate.disruptive.when`{ #chalkosorchestrationrotationsfinishgatedisruptivewhen } | CEL expression, as chalkosLib.cel "…" gives it | required | When the gate disrupts, and passes only with --allow-disruption. |
| `rotations.<name>.finishGate.done`{ #chalkosorchestrationrotationsfinishgatedone } | list of string | `[ ]` | Reasons a DENIED answer counts as OK with. |
| `rotations.<name>.finishGate.hook`{ #chalkosorchestrationrotationsfinishgatehook } | string | required | The hook the step calls, which `chalkos.hooks.<name>.on` sets. |
| `rotations.<name>.finishGate.maxParallel`{ #chalkosorchestrationrotationsfinishgatemaxparallel } | integer of at least 1 | `1` | How many calls of an `on.each` step run at once. |
| `rotations.<name>.finishGate.on`{ #chalkosorchestrationrotationsfinishgateon } | value "target" (singular enum) or chalkosLib.on.anyOf or chalkosLib.on.each of a CEL expression or null | `null` | Where the step runs: `chalkosLib.on.target`, `on.anyOf` or `on.each` of a CEL expression; a node health hook runs on the booting node and takes none. |
| `rotations.<name>.finishGate.when`{ #chalkosorchestrationrotationsfinishgatewhen } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | The targets the step runs for; every target when null. |
| `rotations.<name>.gate`{ #chalkosorchestrationrotationsgate } | submodule or (attribute set) convertible to it or null | `null` | A read hook that must answer OK on a node after its turn before the node counts and the next one's turn comes. |
| `rotations.<name>.gate.args`{ #chalkosorchestrationrotationsgateargs } | map of CEL expression, as chalkosLib.cel "…" gives it or CEL expression or a bool, integer, string, list or attribute set | `{ }` | The hook's arguments by name: CEL, or a Nix value, which the hook gets as it is. |
| `rotations.<name>.gate.completion`{ #chalkosorchestrationrotationsgatecompletion } | boolean | `false` | Whether an afterReboot action runs also after a run stopped or failed. |
| `rotations.<name>.gate.disruptive`{ #chalkosorchestrationrotationsgatedisruptive } | submodule or null | `null` | The condition under which a gate passes only with --allow-disruption, and why. |
| `rotations.<name>.gate.disruptive.reason`{ #chalkosorchestrationrotationsgatedisruptivereason } | CEL expression, as chalkosLib.cel "…" gives it | required | Why, CEL that gives a string. |
| `rotations.<name>.gate.disruptive.when`{ #chalkosorchestrationrotationsgatedisruptivewhen } | CEL expression, as chalkosLib.cel "…" gives it | required | When the gate disrupts, and passes only with --allow-disruption. |
| `rotations.<name>.gate.done`{ #chalkosorchestrationrotationsgatedone } | list of string | `[ ]` | Reasons a DENIED answer counts as OK with. |
| `rotations.<name>.gate.hook`{ #chalkosorchestrationrotationsgatehook } | string | required | The hook the step calls, which `chalkos.hooks.<name>.on` sets. |
| `rotations.<name>.gate.maxParallel`{ #chalkosorchestrationrotationsgatemaxparallel } | integer of at least 1 | `1` | How many calls of an `on.each` step run at once. |
| `rotations.<name>.gate.on`{ #chalkosorchestrationrotationsgateon } | value "target" (singular enum) or chalkosLib.on.anyOf or chalkosLib.on.each of a CEL expression or null | `null` | Where the step runs: `chalkosLib.on.target`, `on.anyOf` or `on.each` of a CEL expression; a node health hook runs on the booting node and takes none. |
| `rotations.<name>.gate.when`{ #chalkosorchestrationrotationsgatewhen } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | The targets the step runs for; every target when null. |
| `rotations.<name>.hooks`{ #chalkosorchestrationrotationshooks } | list of submodule or (attribute set) convertible to it | `[ ]` | Hooks that run on a node in its turn after its materials are delivered, in each phase that changes them. |
| `rotations.<name>.hooks.*.args`{ #chalkosorchestrationrotationshooksargs } | map of CEL expression, as chalkosLib.cel "…" gives it or CEL expression or a bool, integer, string, list or attribute set | `{ }` | The hook's arguments by name: CEL, or a Nix value, which the hook gets as it is. |
| `rotations.<name>.hooks.*.completion`{ #chalkosorchestrationrotationshookscompletion } | boolean | `false` | Whether an afterReboot action runs also after a run stopped or failed. |
| `rotations.<name>.hooks.*.disruptive`{ #chalkosorchestrationrotationshooksdisruptive } | submodule or null | `null` | The condition under which a gate passes only with --allow-disruption, and why. |
| `rotations.<name>.hooks.*.disruptive.reason`{ #chalkosorchestrationrotationshooksdisruptivereason } | CEL expression, as chalkosLib.cel "…" gives it | required | Why, CEL that gives a string. |
| `rotations.<name>.hooks.*.disruptive.when`{ #chalkosorchestrationrotationshooksdisruptivewhen } | CEL expression, as chalkosLib.cel "…" gives it | required | When the gate disrupts, and passes only with --allow-disruption. |
| `rotations.<name>.hooks.*.done`{ #chalkosorchestrationrotationshooksdone } | list of string | `[ ]` | Reasons a DENIED answer counts as OK with. |
| `rotations.<name>.hooks.*.hook`{ #chalkosorchestrationrotationshookshook } | string | required | The hook the step calls, which `chalkos.hooks.<name>.on` sets. |
| `rotations.<name>.hooks.*.maxParallel`{ #chalkosorchestrationrotationshooksmaxparallel } | integer of at least 1 | `1` | How many calls of an `on.each` step run at once. |
| `rotations.<name>.hooks.*.on`{ #chalkosorchestrationrotationshookson } | value "target" (singular enum) or chalkosLib.on.anyOf or chalkosLib.on.each of a CEL expression or null | `null` | Where the step runs: `chalkosLib.on.target`, `on.anyOf` or `on.each` of a CEL expression; a node health hook runs on the booting node and takes none. |
| `rotations.<name>.hooks.*.when`{ #chalkosorchestrationrotationshookswhen } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | The targets the step runs for; every target when null. |
| `rotations.<name>.notes`{ #chalkosorchestrationrotationsnotes } | submodule or (attribute set) convertible to it or null | `null` | A read hook on `on.anyOf` or `on.each` whose message lines a pause prints. |
| `rotations.<name>.notes.args`{ #chalkosorchestrationrotationsnotesargs } | map of CEL expression, as chalkosLib.cel "…" gives it or CEL expression or a bool, integer, string, list or attribute set | `{ }` | The hook's arguments by name: CEL, or a Nix value, which the hook gets as it is. |
| `rotations.<name>.notes.completion`{ #chalkosorchestrationrotationsnotescompletion } | boolean | `false` | Whether an afterReboot action runs also after a run stopped or failed. |
| `rotations.<name>.notes.disruptive`{ #chalkosorchestrationrotationsnotesdisruptive } | submodule or null | `null` | The condition under which a gate passes only with --allow-disruption, and why. |
| `rotations.<name>.notes.disruptive.reason`{ #chalkosorchestrationrotationsnotesdisruptivereason } | CEL expression, as chalkosLib.cel "…" gives it | required | Why, CEL that gives a string. |
| `rotations.<name>.notes.disruptive.when`{ #chalkosorchestrationrotationsnotesdisruptivewhen } | CEL expression, as chalkosLib.cel "…" gives it | required | When the gate disrupts, and passes only with --allow-disruption. |
| `rotations.<name>.notes.done`{ #chalkosorchestrationrotationsnotesdone } | list of string | `[ ]` | Reasons a DENIED answer counts as OK with. |
| `rotations.<name>.notes.hook`{ #chalkosorchestrationrotationsnoteshook } | string | required | The hook the step calls, which `chalkos.hooks.<name>.on` sets. |
| `rotations.<name>.notes.maxParallel`{ #chalkosorchestrationrotationsnotesmaxparallel } | integer of at least 1 | `1` | How many calls of an `on.each` step run at once. |
| `rotations.<name>.notes.on`{ #chalkosorchestrationrotationsnoteson } | value "target" (singular enum) or chalkosLib.on.anyOf or chalkosLib.on.each of a CEL expression or null | `null` | Where the step runs: `chalkosLib.on.target`, `on.anyOf` or `on.each` of a CEL expression; a node health hook runs on the booting node and takes none. |
| `rotations.<name>.notes.when`{ #chalkosorchestrationrotationsnoteswhen } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | The targets the step runs for; every target when null. |
| `rotations.<name>.pauseAfter`{ #chalkosorchestrationrotationspauseafter } | list of one of `accept`, `switch`, `refresh` | `[ ]` | The phases after which the rotation pauses for the operator. |
| `rotations.<name>.refresh`{ #chalkosorchestrationrotationsrefresh } | submodule or (attribute set) convertible to it or null | `null` | A hook that runs on `on.anyOf` or `on.each` once every node applied the refresh phase. |
| `rotations.<name>.refresh.args`{ #chalkosorchestrationrotationsrefreshargs } | map of CEL expression, as chalkosLib.cel "…" gives it or CEL expression or a bool, integer, string, list or attribute set | `{ }` | The hook's arguments by name: CEL, or a Nix value, which the hook gets as it is. |
| `rotations.<name>.refresh.completion`{ #chalkosorchestrationrotationsrefreshcompletion } | boolean | `false` | Whether an afterReboot action runs also after a run stopped or failed. |
| `rotations.<name>.refresh.disruptive`{ #chalkosorchestrationrotationsrefreshdisruptive } | submodule or null | `null` | The condition under which a gate passes only with --allow-disruption, and why. |
| `rotations.<name>.refresh.disruptive.reason`{ #chalkosorchestrationrotationsrefreshdisruptivereason } | CEL expression, as chalkosLib.cel "…" gives it | required | Why, CEL that gives a string. |
| `rotations.<name>.refresh.disruptive.when`{ #chalkosorchestrationrotationsrefreshdisruptivewhen } | CEL expression, as chalkosLib.cel "…" gives it | required | When the gate disrupts, and passes only with --allow-disruption. |
| `rotations.<name>.refresh.done`{ #chalkosorchestrationrotationsrefreshdone } | list of string | `[ ]` | Reasons a DENIED answer counts as OK with. |
| `rotations.<name>.refresh.hook`{ #chalkosorchestrationrotationsrefreshhook } | string | required | The hook the step calls, which `chalkos.hooks.<name>.on` sets. |
| `rotations.<name>.refresh.maxParallel`{ #chalkosorchestrationrotationsrefreshmaxparallel } | integer of at least 1 | `1` | How many calls of an `on.each` step run at once. |
| `rotations.<name>.refresh.on`{ #chalkosorchestrationrotationsrefreshon } | value "target" (singular enum) or chalkosLib.on.anyOf or chalkosLib.on.each of a CEL expression or null | `null` | Where the step runs: `chalkosLib.on.target`, `on.anyOf` or `on.each` of a CEL expression; a node health hook runs on the booting node and takes none. |
| `rotations.<name>.refresh.when`{ #chalkosorchestrationrotationsrefreshwhen } | CEL expression, as chalkosLib.cel "…" gives it or null | `null` | The targets the step runs for; every target when null. |
| `status.admin`{ #chalkosorchestrationstatusadmin } | attribute set or null | `null` | A second status hook, of the admin role, for what readers must not see. chalkctl calls it with an admin certificate alone; the console always. |
| `status.columns`{ #chalkosorchestrationstatuscolumns } | list of submodule | `[ ]` | Columns of chalkctl status. |
| `status.columns.*.name`{ #chalkosorchestrationstatuscolumnsname } | string | required | The column's name. |
| `status.columns.*.value`{ #chalkosorchestrationstatuscolumnsvalue } | CEL expression, as chalkosLib.cel "…" gives it | required | CEL over node. |
| `status.hook`{ #chalkosorchestrationstatushook } | attribute set or null | `null` | The read hook whose facts, of the display schema `status.chalkos.dev/v1`, are the flavor's section of `chalkctl status` and its tab on the console. It takes the reader role. |

## Tests { #tests }

The configs an image's tests give it and what the image should make of them, which nix flake check runs.

### `chalkos.tests` { #chalkostests }

Type: map of submodule · Default: `{ }` · Declared in: [modules/node/runtime/tests.nix](https://github.com/trevex/chalkos/blob/main/modules/node/runtime/tests.nix)

Tests of the image, by a name of the test's own. A config test is a config a node could be
given, and what the image makes of it, the files its outputs render, the refusals it gives
and, for a change, the effects it takes. `chalkos-rules test` runs each config through the
checks chalkd runs for a delivery: the kinds' schemas, change rules, validators, every
output's renderer and check, and the effects' plan. `system.build.chalkosTestResults` holds
what each config test got, `<test>/outputs/<output>/`, `<test>/refusals.json` and
`<test>/effects.json`, and builds whatever the tests got. An orchestration test, from
`chalkosLib.orchestrationTest`, runs the engine against a fake cluster and compares the
run's trail with a golden file. `system.build.chalkosTests` fails when a test does, with a
diff of each output's golden files or of each trail; it lists a `PASS` line per test. An
image's `tests` is its `chalkosTests`, and a flake that exports `chalkos.lib.testsOf` of its
images as its checks has `nix flake check` run them.

Example:

```nix
{
  # A second Peer: bird.conf gets its session, and bird reloads.
  two-peers = {
    before = ./tests/one-peer.yaml;
    config = ./tests/two-peers.yaml;
    outputs.bird-conf = ./tests/two-peers/bird-conf;
    effects = [ "bird" ];
  };
}
```

The options within each, by their path below `chalkos.tests`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `<name>.before`{ #chalkostestsbefore } | path or null | `null` | YAML or JSON file of the node's documents before `config`, which makes the test one of a change from these documents to those of `config`: change rules compare the two, and the effects due are those of the change. It must be accepted, or the test fails. Null makes the test one of a first delivery. Example: `./tests/one-peer.yaml` |
| `<name>.config`{ #chalkostestsconfig } | path or null | `null` | YAML or JSON file of a node's documents, as a delivery gives them: a file of the flake, such as `./tests/two-peers.yaml`, or of the store. The test checks them as a set, as chalkd checks a delivery, without the documents of the node's identity, such as its SystemDisk, which a test need not hold. A test has `config` or `orchestration`. Example: `./tests/two-peers.yaml` |
| `<name>.effects`{ #chalkostestseffects } | list of string or null | `null` | Names of the effects of `chalkos.effects` the change from `before` to `config` takes, sorted by name. An empty list expects none. Null leaves the effects unchecked. A test that sets it needs `before`. Example: `[ "bird" ]` |
| `<name>.facts`{ #chalkostestsfacts } | map of JSON value | `{ }` | Facts that rules and effects' `when` conditions read as `facts.<name>`, by name, each any JSON value. A fact the test leaves out reads as null. Each must be a fact of `chalkos.facts`. Example: `{ greetingLock = { message = "hello"; }; }` |
| `<name>.node`{ #chalkostestsnode } | string | `"example"` | Name of the node, which rules read as `node.name` and renderers and validators as `.node.name`. Rules read the node's static addresses as `node.addresses`, from the test's `config`. |
| `<name>.oldFacts`{ #chalkostestsoldfacts } | map of JSON value | `{ }` | Facts as they were before the change, in the form of `facts`, which the check of `before` and effects' `when` conditions read. Example: `{ greetingLock = null; }` |
| `<name>.orchestration`{ #chalkostestsorchestration } | submodule or null | `null` | An orchestration test, as `chalkosLib.orchestrationTest` gives it: the engine runs `run` against a fake cluster of `nodes`, which run this image, with the hooks' answers scripted, in virtual time, and its trail must equal the file `expect`. It needs `chalkos.orchestration`. |
| `<name>.orchestration.allowDegraded`{ #chalkostestsorchestrationallowdegraded } | string or null | `null` | The reason of `--allow-degraded`; null without it. |
| `<name>.orchestration.allowDisruption`{ #chalkostestsorchestrationallowdisruption } | boolean | `false` | Whether the run has `--allow-disruption`. |
| `<name>.orchestration.expect`{ #chalkostestsorchestrationexpect } | path | required | Golden file of the run's trail: the waves it planned, each line the run says and `run <state>`. The lines of the nodes of a wave that change at once are grouped by node. A rotation's trail is each line the rotation says, its pauses with their notes, the finish's waits and how it ended. Example: `./tests/upgrade.golden` |
| `<name>.orchestration.health`{ #chalkostestsorchestrationhealth } | list of string | `[ ]` | Answers of the descriptor's cluster health hooks, one per look, in the form of `hooks`, unless `hooks` scripts the hook on a node. Each node takes the list from its first entry. Example: `[ "OK" "DENIED LAGGING db-3 is behind" "OK" ]` |
| `<name>.orchestration.hooks`{ #chalkostestsorchestrationhooks } | map of map of list of string | `{ }` | Hooks' answers by hook and node, in order, the last one repeating: `OK [message]`, `RETRY [delay [message]]`, `DENIED REASON [message]`, `FAILED [message]` or `HANG`, which never answers. A hook without answers answers OK, with the node's facts when it gives facts. Example: `{ leader-transfer = { db-2 = [ "RETRY 5s" "OK" ]; }; }` |
| `<name>.orchestration.image.facts`{ #chalkostestsorchestrationimagefacts } | map of JSON value | `{ }` | The flavor facts of the image an upgrade gives, which the descriptor reads as `node.image` once a node runs it, with the field names of the facts' protojson. |
| `<name>.orchestration.image.name`{ #chalkostestsorchestrationimagename } | string | `"${config.chalkos.image.name}-next"` | The name of the image an upgrade gives every node, which carries this image's descriptor and hooks. |
| `<name>.orchestration.maxUnavailable`{ #chalkostestsorchestrationmaxunavailable } | integer of at least 1 | `1` | The run's `--max-unavailable`. |
| `<name>.orchestration.node`{ #chalkostestsorchestrationnode } | string or null | `null` | The node a reboot reboots. |
| `<name>.orchestration.nodes`{ #chalkostestsorchestrationnodes } | map of submodule | required | The cluster's nodes by name, each running this image. |
| `<name>.orchestration.nodes.<name>.config`{ #chalkostestsorchestrationnodesconfig } | path | required | YAML or JSON file of the node's desired documents. Example: `./tests/db-1.yaml` |
| `<name>.orchestration.nodes.<name>.hookFacts`{ #chalkostestsorchestrationnodeshookfacts } | map of map of JSON value | `{ }` | Facts a hook answers with on the node in place of its status, by hook, such as a plan hook's stages. |
| `<name>.orchestration.nodes.<name>.image`{ #chalkostestsorchestrationnodesimage } | map of JSON value | `{ }` | The flavor facts of the image the node runs, which the descriptor reads as `node.image`, with the field names of the facts' protojson. |
| `<name>.orchestration.nodes.<name>.running`{ #chalkostestsorchestrationnodesrunning } | path or null | `null` | YAML or JSON file of the documents the node runs; `config` when null. |
| `<name>.orchestration.nodes.<name>.status`{ #chalkostestsorchestrationnodesstatus } | map of map of JSON value | `{ }` | The node's `node.status`: the facts its flavor's facts hook answers, by flavor. Example: `{ acmedb = { leader = true; member = true; }; }` |
| `<name>.orchestration.run`{ #chalkostestsorchestrationrun } | one of `upgrade`, `reboot`, `deliver`, `rotate`, `bring-up` | required | The run: an upgrade of every node to `image`, a reboot of `node`, a delivery of every node's `config`, a rotation of `target` on a cluster lab whose materials are generated from `chalkos.secrets`, going past every pause, or a bring-up of that cluster from nothing through the descriptor's `bootstrap` and `join`. |
| `<name>.orchestration.set`{ #chalkostestsorchestrationset } | map of map of boolean or signed integer or string | `{ }` | Values of the descriptor's flags by flavor and flag, as `--set` gives them. Example: `{ acmedb = { maxLag = 5; }; }` |
| `<name>.orchestration.target`{ #chalkostestsorchestrationtarget } | string or null | `null` | The material or group of `chalkos.secrets` a rotation rotates. Example: `"fixture"` |
| `<name>.outputs`{ #chalkostestsoutputs } | map of path | `{ }` | Golden files of outputs of `chalkos.outputs`, by output: a directory that holds exactly the files the output renders from `config`, with the hash of each store path written as `eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee`. A missing, extra or different file fails the test. An output left out is rendered and checked, but its files are not compared. An output that renders no files has no golden directory in a flake of a git repository, as git keeps no empty directory, so a test leaves it out. Example: `{ bird-conf = ./tests/two-peers/bird-conf; }` |
| `<name>.refusals`{ #chalkostestsrefusals } | list of submodule | `[ ]` | The refusals the config gets, from the kinds' schemas, change rules, validators and outputs' checks, in the order chalkctl prints them, each once. They are always compared: the default, an empty list, expects the config to be accepted. |
| `<name>.refusals.*.kind`{ #chalkostestsrefusalskind } | string | `""` | Kind of the refused document; empty for a refusal of no one document. Example: `"Peer"` |
| `<name>.refusals.*.message`{ #chalkostestsrefusalsmessage } | string | required | The refusal's message, exactly as chalkctl prints it. Example: `"enp3s0 has no Network document"` |
| `<name>.refusals.*.name`{ #chalkostestsrefusalsname } | string | `""` | Name of the refused document; empty for a refusal of no one document. Example: `"uplink"` |
| `<name>.refusals.*.path`{ #chalkostestsrefusalspath } | string | `""` | Path of the refused field in the document; empty for the whole document. Example: `"spec.interfaces[2]"` |

Example of `<name>.orchestration`:

```nix
chalkosLib.orchestrationTest {
  run = "upgrade";
  nodes.db-1 = { config = ./tests/db.yaml; status.acmedb.member = true; };
  expect = ./tests/upgrade.golden;
}
```

Example of `<name>.refusals`:

```nix
[
  {
    kind = "Peer";
    message = "enp3s0 has no Network document; bird binds the session to an interface the node configures";
    name = "uplink";
    path = "spec.interfaces[2]";
  }
]
```

### `chalkos.testsOnBuild` { #chalkostestsonbuild }

Type: boolean · Default: `false` · Declared in: [modules/node/runtime/tests.nix](https://github.com/trevex/chalkos/blob/main/modules/node/runtime/tests.nix)

Whether the image directory's build runs the tests of `chalkos.tests` and fails when one
does. The tests change neither the image's content nor its root hash; without this,
`nix flake check` runs them through `chalkos.lib.testsOf`.

## Image directory { #image-directory }

The files a flavor adds to its image's directory, which chalkctl reads with the schemas.

### `chalkos.imageDirectory.annotations` { #chalkosimagedirectoryannotations }

Type: map of string · Default: `{ }` · Declared in: [modules/node/base/image-directory.nix](https://github.com/trevex/chalkos/blob/main/modules/node/base/image-directory.nix)

Annotations of the image's OCI manifest by key, which `metadata.json` records and
`chalkbuild oci` writes into the manifest. The image sets
`org.opencontainers.image.revision` and `org.opencontainers.image.version` from mkImage's
[`revision`](mkimages.md#revision) and [`tag`](mkimages.md#tag) when it is given them, and
a flavor may add its own.
Like the revision and tag, they change no root hash.

Example:

```nix
{
  "org.opencontainers.image.source" = "https://github.com/example/cluster";
}
```

## Flavor { #flavor }

The flavor an image carries and its facts, which its flavor module sets.

### `chalkos.flavor` { #chalkosflavor }

Type: string or null · Default: `null` · Declared in: [modules/node/flavor.nix](https://github.com/trevex/chalkos/blob/main/modules/node/flavor.nix)

The flavor the image carries, which its flavor module sets; null for a plain image. An image
carries one flavor at most.

Example: `"chalktest"`

### `chalkos.flavorFacts` { #chalkosflavorfacts }

Type: map of any or null · Default: `null` · Declared in: [modules/node/flavor.nix](https://github.com/trevex/chalkos/blob/main/modules/node/flavor.nix)

The facts of the image's flavor: a JSON object the image carries as
/etc/chalkos/flavor-facts.json and its contract as `flavor-facts.json`, which a node's
`Contract` serves and orchestration expressions read as `node.image`. Null for a flavor
without facts. It needs `chalkos.flavor`.

Example: `{ kubernetes = "1.37.3"; }`

## Managed secrets { #managed-secrets }

The materials a flavor's clusters hold in the secrets file, the leaves issued from them, what each node receives and the units that read them, which the image builds into /etc/chalkos/secrets.json.

### `chalkos.secrets.grantTo` { #chalkossecretsgrantto }

Type: map of list of string · Default: `{ }` · Declared in: [modules/node/secrets.nix](https://github.com/trevex/chalkos/blob/main/modules/node/secrets.nix)

The materials and leaves each unit, by its name such as `acmedb.service`, reads as systemd
credentials: each file of a material is the credential `material_<name>.<file>`, such as
`material_replicationCA.cert.pem`, in the unit's `$CREDENTIALS_DIRECTORY`. `node` grants
the node's own certificate and key, `material_node.cert.pem` and `material_node.key.pem`,
with which a flavor's service talks to other nodes of its cluster as the node does;
chalkd restarts the unit once the certificate is renewed. The node's public trust, which
`pkg/nodetrust` reads, is in `/run/chalkos/node`.

### `chalkos.secrets.leaves` { #chalkossecretsleaves }

Type: map of submodule · Default: `{ }` · Declared in: [modules/node/secrets.nix](https://github.com/trevex/chalkos/blob/main/modules/node/secrets.nix)

Certificates issued for each node that receives them, from an x509-ca material, when
materials are delivered. They are never stored in the secrets file.

The options within each, by their path below `chalkos.secrets.leaves`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `<name>.dnsNames`{ #chalkossecretsleavesdnsnames } | CEL expression, as chalkosLib.cel "…" writes one or null | `null` | CEL: a list of the leaf's DNS names. |
| `<name>.from`{ #chalkossecretsleavesfrom } | string matching `[a-z][a-zA-Z0-9]*` | required | The x509-ca material that issues the leaf. |
| `<name>.ipAddresses`{ #chalkossecretsleavesipaddresses } | CEL expression, as chalkosLib.cel "…" writes one or null | `null` | CEL: a list of the leaf's IP addresses. |
| `<name>.lifetime`{ #chalkossecretsleaveslifetime } | string matching `[0-9]+[ydhm]` | required | Lifetime of the leaf. |
| `<name>.renewBefore`{ #chalkossecretsleavesrenewbefore } | string matching `[0-9]+[ydhm]` or null | `null` | How long before it expires the leaf is issued anew. |
| `<name>.subject.commonName`{ #chalkossecretsleavessubjectcommonname } | CEL expression, as chalkosLib.cel "…" writes one | `{ }` | CEL: the leaf's common name. |
| `<name>.subject.organizations`{ #chalkossecretsleavessubjectorganizations } | list of non-empty string | `[ ]` | Organizations of the leaf's subject. |
| `<name>.usages`{ #chalkossecretsleavesusages } | non-empty (list of (one of "server", "client")) | required | What the leaf authenticates. |

### `chalkos.secrets.materials` { #chalkossecretsmaterials }

Type: map of submodule · Default: `{ }` · Declared in: [modules/node/secrets.nix](https://github.com/trevex/chalkos/blob/main/modules/node/secrets.nix)

Managed materials of the image's flavor by name, which `chalkctl secrets sync` generates
for each cluster and keeps in the secrets file. A name starts with a lower-case letter and
holds letters and digits; `nodeCA` is core material's.

The options within each, by their path below `chalkos.secrets.materials`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `<name>.algorithm`{ #chalkossecretsmaterialsalgorithm } | one of `ecdsa-p256`, `ed25519`, `rsa-3072` | `"ecdsa-p256"` | Key algorithm of an x509-ca (ecdsa-p256 only) or a signing-key. |
| `<name>.bytes`{ #chalkossecretsmaterialsbytes } | integer between 16 and 64 (both inclusive) | `32` | Size of a named-symmetric-key or a random value. |
| `<name>.group`{ #chalkossecretsmaterialsgroup } | string matching `[a-z][a-zA-Z0-9]*` or null | `null` | Group of materials rotated together. |
| `<name>.lifetime`{ #chalkossecretsmaterialslifetime } | string matching `[0-9]+[ydhm]` | `"10y"` | Lifetime of an x509-ca, such as 10y or 90d. |
| `<name>.nameTemplate`{ #chalkossecretsmaterialsnametemplate } | string matching `[a-z0-9-]*[{]time[}][a-z0-9-]*` | `"key-{time}"` | Name of a named-symmetric-key; {time} is its creation time. |
| `<name>.subject`{ #chalkossecretsmaterialssubject } | submodule or null | `null` | Subject of an x509-ca. |
| `<name>.subject.commonName`{ #chalkossecretsmaterialssubjectcommonname } | non-empty string | required | Common name of the CA. |
| `<name>.subject.organizations`{ #chalkossecretsmaterialssubjectorganizations } | list of non-empty string | `[ ]` | Organizations of the CA's subject. |
| `<name>.type`{ #chalkossecretsmaterialstype } | one of `x509-ca`, `signing-key`, `named-symmetric-key`, `random` | required | Type of the material. The set is closed. |

### `chalkos.secrets.shares` { #chalkossecretsshares }

Type: list of submodule · Default: `[ ]` · Declared in: [modules/node/secrets.nix](https://github.com/trevex/chalkos/blob/main/modules/node/secrets.nix)

What the nodes each share's `to` selects receive: materials with their keys (`key`), their
certificates or public keys alone (`trust`), and leaves issued for each node (`leaves`).

The options within each, by their path below `chalkos.secrets.shares`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `*.key`{ #chalkossecretsshareskey } | list of string | `[ ]` | Materials received with their keys and accepted values; nodeCA among them. |
| `*.leaves`{ #chalkossecretssharesleaves } | list of string | `[ ]` | Leaves issued for each receiving node. |
| `*.to`{ #chalkossecretssharesto } | CEL expression, as chalkosLib.cel "…" writes one | `{ }` | CEL over node and role: the nodes that receive the share. |
| `*.trust`{ #chalkossecretssharestrust } | list of string | `[ ]` | Materials received as certificates or public keys alone. |

## Node certificates { #node-certificates }

How the image's nodes renew their node certificates when they hold no node CA.

### `chalkos.nodeCertificate.renewVia` { #chalkosnodecertificaterenewvia }

Type: submodule or null · Default: `null` · Declared in: [modules/node/node-certificate.nix](https://github.com/trevex/chalkos/blob/main/modules/node/node-certificate.nix)

Where a node of the image that holds no node CA renews its node certificate: chalkd at an
Endpoint, which signs it with the node CA it holds, through
`NodeService.IssueNodeCertificate`. A node that holds its cluster's node CA, with its key,
as `chalkos.secrets.shares` gives it to some nodes, signs its own renewal. Null leaves the
renewal to `chalkctl node renew` on the nodes that hold no node CA.

The options within each, by their path below `chalkos.nodeCertificate.renewVia`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `endpoint`{ #chalkosnodecertificaterenewviaendpoint } | CEL expression, as chalkosLib.cel "…" gives it | `{ }` | CEL over `config`, the config the node runs, and `node`, as an effect's `when` reads them, that gives the name of an `Endpoint` document. The node renews its certificate through chalkd at the Endpoint's addresses, in order, never its host name. |
| `port`{ #chalkosnodecertificaterenewviaport } | string | `"chalkd"` | The name of the Endpoint's port chalkd serves at; chalkd's port 50000 when the Endpoint has no port of the name. |

Example of `endpoint`:

```nix
chalkosLib.cel "config[\"acme.example/v1\"].Cluster[\"main\"].spec.endpoint.name"
```

## Status { #status }

The certificates and trusted keys of the image's services that a node reports in Status.

### `chalkos.certificates` { #chalkoscertificates }

Type: map of submodule · Default: `{ }` · Declared in: [modules/node/status-files.nix](https://github.com/trevex/chalkos/blob/main/modules/node/status-files.nix)

Certificates the image's services keep, by the name Status reports each under: its expiry,
fingerprint and a warning once less than a third of its lifetime remains. The node reports
its own certificates, the OS CA and the x509-ca materials and leaves it holds, as
`material <name>` and `leaf <name>`, without a declaration; those names are reserved.

The options within each, by their path below `chalkos.certificates`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `<name>.file`{ #chalkoscertificatesfile } | string | required | Absolute path of a PEM file whose first certificate is reported. Example: `"/var/lib/acmedb/pki/server.crt"` |
| `<name>.optional`{ #chalkoscertificatesoptional } | boolean | `false` | Leave the certificate out of Status while the file is missing, as before its service first writes it; otherwise Status names the missing file as its problem. |

### `chalkos.trusts` { #chalkostrusts }

Type: map of submodule · Default: `{ }` · Declared in: [modules/node/status-files.nix](https://github.com/trevex/chalkos/blob/main/modules/node/status-files.nix)

What the image's services trust, by the name Status reports each under: the fingerprints of
the certificates and public keys of its files.

The options within each, by their path below `chalkos.trusts`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `<name>.files`{ #chalkostrustsfiles } | non-empty (list of string) | required | Absolute paths of PEM files of certificates and public keys the service trusts. |
| `<name>.issuingLeaf`{ #chalkostrustsissuingleaf } | string or null | `null` | Absolute path of a certificate one of them issued, which tells Status the one the service issues with. |

## chalkosLib { #chalkoslib }

Every image's NixOS modules get `chalkosLib` as a module argument; add it to a module's
arguments, as in `{ chalkosLib, config, lib, ... }:`. Code inside the module, submodules
included, uses that argument. The flake's `lib` holds the same functions, beside `mkImages`, for
code outside an image.

`chalkosLib` holds the type and the `mkOption` of an extension kind's fields, the renderers of
`chalkos.outputs.<name>.render`, the checks of `chalkos.outputs.<name>.check`, the validators of
`chalkos.validators.<name>.program`, the common effects and the sandboxes of units.
`chalkosLib.internal` holds chalkos's own helpers; it is not part of the extension API and changes
without notice.

| Helper | Arguments | Result |
| --- | --- | --- |
| `chalkosLib.mkOption`{ #chalkoslibmkoption } | `lib.mkOption`'s; `rules`, a list of `{ rule; message or messageExpression; takes ? "refuse"; reason ? null; description ? null; }`; `unique`, `true` or one or a list of `{ across ? "kind" or "list"; by ? [ field or { field; as; } ]; as ? null; hint ? null; }`; `maxItems`, a positive integer; and `fixed`, `"node"`, `"cluster"` or both in a list | An option for a field of a kind, with the field's change rules, the values that must not repeat, the most items a list holds and whether the field is fixed per node or held alike across the cluster. The build fails on a `unique` that does not fit the field's type, on a `maxItems` on a field that is no list, on `fixed = "node"` in a kind without `state` or on a field that a valid config may leave without a value (below a nullable group, or with neither a default the schema carries nor a required value), and on `fixed` inside a list's items or a map's values. |
| `chalkosLib.types.ref`{ #chalkoslibtypesref } | a kind's name, or `{ kind; reserved ? [ ]; }` | Type of a field that holds the name of a document of the kind. The build fails when the image lacks the kind. chalkctl and chalkd refuse a config whose field names a document the config lacks. Names in `reserved` stand for something that is no document: the field takes them as they are, and no document of the kind may take them as its name. |
| `chalkosLib.types.secretRef`{ #chalkoslibtypessecretref } | — | Type of a field that holds a reference to a key of a Secret: `secretRef` with `name` and `key`. |
| `chalkosLib.types.endpointRef`{ #chalkoslibtypesendpointref } | — | Type of a field that holds a reference to an Endpoint: its `name` and, optionally, the `name` of one of its `ports` as `port`. Declare the field as `endpointRef`, so a document reads `endpointRef: {name: api, port: apiserver}`. chalkctl and chalkd refuse a config that lacks the Endpoint or whose Endpoint has no port of that name. |
| `chalkosLib.types.address`{ #chalkoslibtypesaddress } | — | Type of a field that holds an IPv4 or IPv6 address. Its schema has `format: ip`: chalkctl and chalkd refuse an IPv4 address with leading zeros or a number above 255, and an IPv6 address with a zone. Rules read the value with `ip()`. |
| `chalkosLib.types.prefix`{ #chalkoslibtypesprefix } | — | Type of a field that holds an address range: an address, a slash and a prefix length of at most 32 for IPv4 or 128 for IPv6. Its schema has `format: cidr`, which chalkctl and chalkd check. Rules read the value with `cidr()`. |
| `chalkosLib.types.portRange`{ #chalkoslibtypesportrange } | — | Type of a field that holds a port from 1 to 65535, as a number, or a range of ports, as the string `"<first>-<last>"`. Its schema has `format: port-range` for the string: chalkctl and chalkd refuse a range whose first port is higher than its last. |
| `chalkosLib.types.imageReference`{ #chalkoslibtypesimagereference } | — | Type of a field that holds a container image reference: a registry, a repository and a tag, a digest or both, as `registry.example/app:v1.2.3@sha256:<digest>`. Its schema has `format: image-reference`, which chalkctl and chalkd check. |
| `chalkosLib.types.embeddedObject`{ #chalkoslibtypesembeddedobject } | — | Type of a field that holds an object of its own `apiVersion`, `kind` and `metadata`, such as a Kubernetes manifest, which a flavor's service applies as it is. Its schema has `x-chalkos-embedded-object`. An embedded object may be a Secret, so the build refuses a kind whose spec embeds one unless the kind sets `withheld = true`: its documents then reach only the units granted the kind, as credentials, and the rules, effects and chalkctl read each embedded Secret's `data` and `stringData` as their SHA-256. |
| `chalkosLib.render.template`{ #chalkoslibrendertemplate } | a path ending in `.tmpl` | Renderer of a Go `text/template` into one file, named as the template less `.tmpl`; a missing or null key prints as nothing. |
| `chalkosLib.render.jq`{ #chalkoslibrenderjq } | a path ending in `.jq` | Renderer of a jq program into one file, named as the program less `.jq`; a string is written raw. |
| `chalkosLib.render.documents`{ #chalkoslibrenderdocuments } | a list of kind names | Renderer of the documents of those kinds as they are, each as `<Kind>/<name>.json`. |
| `chalkosLib.check.run`{ #chalkoslibcheckrun } | a list of a program and its arguments | Check that runs the program once, with `$OUT` in the arguments replaced by the directory of the rendered files. It fails when the program exits with a status other than 0. |
| `chalkosLib.check.each`{ #chalkoslibcheckeach } | a glob below `$OUT`, then a list of a program and its arguments | Check that runs the program once for each file the glob matches, in the order of their names, with `$FILE` in the arguments replaced by the file's path and `$OUT` by the directory. It passes when no file matches, and fails at the first file the program refuses. |
| `chalkosLib.validate.jq`{ #chalkoslibvalidatejq } | a path to a jq program | Validator that runs the jq program on its input, the documents by kind as a renderer reads them; what the program outputs is the report of refusals. |
| `chalkosLib.restartOn`{ #chalkoslibrestarton } | `{ outputs ? [ ], kinds ? [ ] }`, then a list of units | Effect that restarts the units when one of the outputs, the documents of one of the kinds or a value of a Secret they reference changed. |
| `chalkosLib.reloadOn`{ #chalkoslibreloadon } | `{ outputs ? [ ], kinds ? [ ] }`, then a list of units | Effect that reloads the units when one of the outputs, the documents of one of the kinds or a value of a Secret they reference changed. |
| `chalkosLib.sandbox.noExec`{ #chalkoslibsandboxnoexec } | — | A unit's `serviceConfig` in which programs run from the store alone: `NoExecPaths=/` and `ExecPaths=/nix/store`. Merge it into the unit's own with `//`. |
| `chalkosLib.sandbox.hardened`{ #chalkoslibsandboxhardened } | — | A service's `serviceConfig` sandbox that starts from nothing: `noExec`, an empty capability bounding set, Unix sockets alone, no new privileges, a read-only system (`ProtectSystem=strict`), no devices, no home, a private `/tmp`, kernel settings, modules, logs, cgroups, clock and host name out of reach, no namespaces and the system calls of `@system-service`. Widen `CapabilityBoundingSet` and `RestrictAddressFamilies` to what the service needs, and name the paths it writes in `ReadWritePaths`. [Write units without a shell](../build/shell-free.md#write-units-without-a-shell) shows it on a unit. |
| `chalkosLib.sandbox.rootNoCaps`{ #chalkoslibsandboxrootnocaps } | — | A `serviceConfig` sandbox for a unit that runs as root but needs no capability and no network: `noExec`, an empty capability bounding set, no new privileges, a private network, Unix sockets alone, a read-only system, no home, kernel tunables, modules and cgroups out of reach, no writable executable memory, a locked personality, no realtime scheduling, and the native system calls of `@system-service`. As root, the unit can still ask systemd over its socket to start any unit. |
| `chalkosLib.cel.documents`{ #chalkoslibceldocuments } | a config's name in CEL (`"config"` or `"oldConfig"`), an apiVersion, a kind | CEL for the documents of the kind in that config, by name; an empty map when the config holds none. |
| `chalkosLib.cel.specs`{ #chalkoslibcelspecs } | a config's name, an apiVersion, a kind | CEL for the specs of the kind's documents, in the order of their names. A kind that a node holds once compares equal whatever its document is named. |
| `chalkosLib.cel.specsChanged`{ #chalkoslibcelspecschanged } | an apiVersion, a kind | CEL that is true when the specs of the kind differ between `oldConfig` and `config`, for a change rule or an effect's `when`. |
| `chalkosLib.cel.oneOrMany`{ #chalkoslibceloneormany } | a CEL expression | CEL for the value as a list. A section or value of a networkd document is one item or a list of them. |
| `chalkosLib.cel.matchNames`{ #chalkoslibcelmatchnames } | a config's name | CEL for the names and globs of `Name=` in the `[Match]` sections of the config's `Network` documents, as one string with a space before and after each. |
| `chalkosLib.cel`{ #chalkoslibcel } | a CEL expression | The expression marked as CEL of `chalkos.orchestration` and of `chalkos.secrets` (a share's `to`, a leaf's subject and names), as `{ __cel = expr; }`. A step's argument given this way is evaluated by the engine; an argument given as a Nix value reaches the hook as that value. The build checks every expression against the variables of its place. |
| `chalkosLib.hook`{ #chalkoslibhook } | `{ program ? null; builtin ? false; role ? "operator"; sandbox ? chalkosLib.sandbox.hardened; materials ? [ ]; }` | A hook of `chalkos.hooks`: a program built with `pkg/hook`, or with `builtin = true` a built-in hook of chalkd's plugin for the image's flavor, the role a caller needs (`reader`, `operator` or `admin`), and the program's unit settings. chalkd starts every hook unit with no capabilities, no devices, a private `/tmp` and STATE hidden; the sandbox widens that with `CapabilityBoundingSet`, `DeviceAllow`, `PrivateTmp = false` or `BindReadOnlyPaths` of a path below STATE. `materials` names materials, and `node` for the node's own certificate, the program gets as its credentials `material_<material>.<file>`. `config.chalkos.hooks.<name>.on <where> <step>` builds a step that calls the hook. |
| `chalkosLib.on.target`{ #chalkoslibontarget } | — | Where a step runs: on the node the step is about. |
| `chalkosLib.on.anyOf`{ #chalkoslibonanyof } | a `chalkosLib.cel` expression | Where a step runs: on one node the expression selects, which the engine picks and keeps for the run. |
| `chalkosLib.on.each`{ #chalkosliboneach } | a `chalkosLib.cel` expression | Where a step runs: on every node the expression selects, at most the step's `maxParallel` at once. |
| `chalkosLib.on.engine.issue`{ #chalkoslibonengineissue } | `{ name; from; subject; validity; usages ? [ "client" ]; output ? null; }` | An operation's step that issues a leaf from the managed `x509-ca` material `from` of the cluster, in chalkctl. `subject.commonName`, `subject.organizations` and `validity` are CEL or Nix values; later steps read the leaf as `steps.<name>.cert`, `.key` and `.ca`. |
| `chalkosLib.on.engine.render`{ #chalkoslibonenginerender } | `{ template; values ? { }; name ? "render"; output ? null; }` | An operation's step that renders a Go `text/template`, a path read into the descriptor, with `values` given by CEL. A value the template names that `values` lacks fails the step. |
| `chalkosLib.operation`{ #chalkosliboperation } | `{ help; args ? { }; steps; cli ? false; }` | An operation of `chalkos.orchestration.operations`: its help, its arguments as `lib.mkOption`s of type `bool`, `int`, `str`, `listOf str` or `chalkosLib.types.duration`, and its steps in order. An argument `maxMoves` is the flag `--max-moves` and `args.maxMoves` in CEL; an argument of another type fails the evaluation. |
| `chalkosLib.cel.endpointURL`{ #chalkoslibcelendpointurl } | CEL that gives an `endpointRef` | CEL for the URL of the port the reference names of the `Endpoint` it names, read from `endpoints`: `chalkosLib.cel.endpointURL "config.documents.Cluster.spec.endpoint"`. |
| `chalkosLib.types.duration`{ #chalkoslibtypesduration } | — | The type of a duration as Go reads it, such as `10s`, `2m` or `8h`. An operation's argument of this type is a flag that chalkctl checks. |
| `chalkosLib.exampleTests`{ #chalkoslibexampletests } | a prefix, a directory | Tests for `chalkos.tests`, one per YAML or JSON file of the directory, named `<prefix>-<file name without extension>`. Each test checks that the image accepts the file as its config, renders every output from it and passes the outputs' checks. The build fails when two files give the same name, such as `a.yaml` and `a.json`. |
| `chalkosLib.orchestrationTest`{ #chalkosliborchestrationtest } | `{ run; nodes; expect; node ? null; image ? { }; hooks ? { }; health ? [ ]; set ? { }; allowDisruption ? false; allowDegraded ? null; maxUnavailable ? 1; }` | An orchestration test for `chalkos.tests`: the engine runs `run` (`upgrade`, `reboot` of `node` or `deliver`) against a fake cluster of `nodes`, each with its `config` file and the facts of its `status.<flavor>`, with the hooks' answers that `hooks` and `health` script, in virtual time. The build fails when the run's trail differs from the file `expect`. The image needs `chalkos.orchestration`. [Test an extension](../build/test-an-extension.md#test-orchestration) shows an example. |

### A flavor module { #a-flavor-module }

A flavor is what an image's own module adds: the module sets
`chalkos.flavor` to the flavor's name, which the image writes to `/etc/chalkos/flavor`. An image
carries one flavor at most. This module turns the files of `./examples` into tests and restarts
`acmedb.service` when the specs of the `Database` documents change:

```nix
# The acmedb flavor's module.
{ chalkosLib, ... }:
{
  chalkos.flavor = "acmedb";
  chalkos.tests = chalkosLib.exampleTests "acmedb" ./examples;
  chalkos.effects.acmedb = {
    when = chalkosLib.cel.specsChanged "db.acme.example/v1" "Database";
    restart = [ "acmedb.service" ];
  };
}
```

A node runs the flavor's API only with a chalkd built with the flavor's plugin.
[Build programs with a flavor of your own](../contribute/internals/flavors.md#build-programs-with-a-flavor-of-your-own)
shows how to build one and put it in the image.

Sources: the option declarations of the node modules in `modules/node/`, through
nixosOptionsDoc, and `lib/chalkos.nix`.
