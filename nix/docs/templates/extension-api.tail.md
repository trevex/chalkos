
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
| `chalkosLib.simulation`{ #chalkoslibsimulation } | `{ scenarios; model ? null; goldens ? null; explore ? { seeds = "1-64"; }; }` | A simulation test for `chalkos.tests`: chalksim runs the image's descriptor and hook table through each scenario file under `scenarios` in virtual time and checks its expectations, golden files and invariants, and explores each exploration scenario over `explore.seeds`. `model` replaces the flavor model the scenarios name, and `goldens` is the directory their golden files are relative to. The image needs `chalkos.orchestration`, and `system.build.chalksim` is chalksim with its bundle preset. |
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

The stock chalkd runs every flavor: a flavor's own work runs in its hook programs and its own
units.
[The flavor's part on the node](../contribute/internals/flavors.md#the-flavors-part-on-the-node)
lists what a flavor's module declares.
