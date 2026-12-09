---
title: "Test an extension"
description: "Check what an image renders, refuses and reloads for a config, with tests that nix flake check runs"
---

# Test an extension

This page is for an image author whose extension renders files, refuses configs or reloads
services. At the end the extension carries tests: config files a node could be given, each with
the files its outputs render, the refusals it gets or the effects a change to it takes.
`nix flake check` runs them before any node gets the image. The examples use the tests of the
[extensions example](https://github.com/chalkos-dev/chalkos/tree/main/examples/extensions) and its
`Hardware` and `Rack` kinds.

A test runs a config through the checks chalkd runs for a delivery: the kinds' schemas, the change
rules, the validators, every output's renderer and check, and the plan of effects. It runs them in
the Nix sandbox, without a node, and compares what it got with what the test expects.

## Before you begin

You need an image flake made with `mkImages`, as [Your first image flake](first-image.md) makes
it, and an extension with an output, a validator or an effect, as
[Render config files](render-config.md), [Validate config with a program](validate-config.md) and
[React to changes](react-to-changes.md) declare them.

## A test is a config and what the image makes of it

`chalkos.tests.<name>` declares a test. `hardware.nix` declares this one:

```nix title="hardware.nix"
--8<-- "examples/extensions/hardware.nix:test"
```

`config` is a YAML or JSON file of a node's documents, as a delivery gives them. The test checks
them as a set, without the documents of the node's identity, so a test's file need not hold a
`SystemDisk`, and holds only the documents it is about. `hardware-examples/server.yaml` holds one
`Hardware` document:

```yaml title="hardware-examples/server.yaml"
--8<-- "examples/extensions/hardware-examples/server.yaml"
```

The other fields say what the test expects:

| Field | Default | What it holds |
| --- | --- | --- |
| `outputs.<output>` | `{ }` | A directory of the files the output renders, its golden files. |
| `refusals` | `[ ]` | The refusals the config gets. The default expects it accepted. |
| `before` | `null` | The documents before `config`, which make the test one of a change. |
| `effects` | `null` | The names of the effects the change takes. `null` leaves them unchecked. |
| `node` | `example` | The node's name, which rules read as `node.name` and programs as `.node.name`. Rules read the node's static addresses as `node.addresses`, from `config`. |
| `facts`, `oldFacts` | `{ }` | The facts that rules and effects' `when` read, by name, after and before the change. |

The refusals are always compared, so every test also checks that its config is accepted or
refused as expected. An output the test leaves out of `outputs` is rendered and checked all the
same, only its files are not compared. The
[extension API](../reference/extension-api.md#chalkostests) lists each field.

Besides the extension's tests, an image carries chalkos's tests of its `chrony` and `networkd`
outputs, one per config file of `modules/node/examples`, such as `chrony-servers` and
`networkd-vlan`.

## Golden files hold what an output renders

`outputs.hardware = ./tests/server/hardware` names a directory that holds exactly the files
`hardware` renders from the config. A missing, extra or different file fails the test.

The golden files are what the test renders, once checked by eye. Declare the test without
`outputs`, and build what each test got:

```sh
nix build .#nixosConfigurations.node-metal.config.system.build.chalkosTestResults
```

The build succeeds whatever the tests got. `result` holds a directory per test, with every output
the test rendered:

```console
$ cat result/summary.txt
PASS chrony-empty
PASS chrony-servers
PASS hardware-server
PASS networkd-none
PASS networkd-static
PASS networkd-vlan
$ ls result/hardware-server result/hardware-server/outputs
result/hardware-server:
effects.json  outputs  refusals.json

result/hardware-server/outputs:
chrony  hardware  networkd
```

Read `result/hardware-server/outputs/hardware/hardware.env`. When it is the file the unit should
get, copy the directory into the flake, add it to git, since a flake sees only the files git
tracks, and name it in the test:

```sh
mkdir -p tests/server
cp -r --no-preserve=mode result/hardware-server/outputs/hardware tests/server/hardware
git add tests/server
```

A store path in a rendered file changes whenever a dependency of the image changes, so the test
writes the hash of each store path as `eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee`, in the results and in the
golden files alike. A resolver's rendered `unbound.conf` holds this line:

```text
  trust-anchor-file: "/nix/store/eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee-dns-root-data-2025-04-14/root.key"
```

An output that renders no files has no golden directory in a git repository, because git keeps no
empty directory, so a test leaves such an output out of `outputs`.

## Refusals name the document, the field and the message

A test of a config the image refuses lists the refusals it expects. The `Rack` rule of
[Guard changes with rules and facts](guard-changes.md#read-node-state-from-a-fact) reads the fact
`rackSurvey`, which a test gives in `facts`. This test gives a survey that found the node
elsewhere than its `Rack` says:

```nix
chalkos.tests.rack-moved = {
  config = ./tests/rack.yaml;
  facts.rackSurvey = {
    location = "rack-b/u3";
  };
  refusals = [
    {
      kind = "Rack";
      name = "rack";
      path = "spec.location";
      message = "the survey found the node at rack-b/u3, not at rack-a/u12; fix the location, or survey the node again";
    }
  ];
};
```

Each refusal has the fields of a validator's report: `kind` and `name` of the document, `path` of
the field, and `message` exactly as chalkctl prints it. The test compares the whole list, in the
order chalkctl prints the refusals, each once. `result/<test>/refusals.json` holds what the test
got:

```console
$ cat result/rack-moved/refusals.json
[{"kind":"Rack","name":"rack","path":"spec.location","message":"the survey found the node at rack-b/u3, not at rack-a/u12; fix the location, or survey the node again"}]
```

Refusals come from every stage of the check. A change rule that reads `oldSelf` refuses only in a
test with `before`, since the rule compares with the config the node runs.

A schema's refusal, and any other failure of the check that names no field, has an empty `kind`,
`name` and `path`. A `Hardware` with `model` misspelled as `modle` gets this one:

```json
[{"kind":"","name":"","path":"","message":"Hardware \"hardware\": - at '/spec': additional properties 'modle' not allowed\n- at '/spec': missing property 'model'"}]
```

A test of such a refusal leaves those three fields out, since each defaults to the empty string,
and gives the `message` alone.

## Effects are those of a change

A test with `before` checks a change from the documents of `before` to those of `config`. The
change rules compare the two, and the effects due are those of the change. Here `config` gives the
server of `hardware-examples/server.yaml` the asset tag `HL-0043`. `hardware.env` changes, so the
effect `hardware-info` of [React to changes](react-to-changes.md) fires:

```nix
chalkos.tests.hardware-new-asset-tag = {
  before = ./hardware-examples/server.yaml;
  config = ./tests/new-asset-tag.yaml;
  effects = [ "hardware-info" ];
};
```

```console
$ cat result/hardware-new-asset-tag/effects.json
["hardware-info"]
```

`effects` lists the names of the effects of `chalkos.effects` the change takes, sorted by name, as
chalkd's plan lists them, and `[ ]` expects none. A test that sets `effects` needs `before`.
Without it the evaluation fails:

```text
error: chalkos.tests.hardware-new-asset-tag.effects: effects are those of a change, so the test needs before
```

A `before` that the image refuses fails the test.

An effect whose `when` reads a fact gets that fact from the test's `facts`, and from `oldFacts` for
the state before the change. A fact the test leaves out reads as null, and a fact the image does
not declare fails the evaluation.

## Test orchestration

An image of a flavor with a descriptor, as [Orchestrate a flavor](orchestrate-a-flavor.md)
declares it, tests its runs with `chalkosLib.simulation`. chalksim runs the engine against
simulated clusters of nodes that run the image. The nodes answer the node API and the image's hooks
as each scenario scripts them, and the run takes no real time. A scenario states what the run must
show, and can keep its trail in a golden file. No node or VM is needed.

Take an `acmedb` descriptor whose voters change one at a time, the leader last. Before a reboot, a
`quorum` gate runs on another voter, and `leader-transfer` and `drain` run on the node. After the
reboot, `uncordon` runs on the node, and a cluster health hook, `health`, runs on a voter. The
image declares a directory of scenarios:

```nix
chalkos.tests.orchestration = chalkosLib.simulation { scenarios = ./sim; };
```

The following scenario, `sim/upgrade-order.yaml`, upgrades three voters. `leader-transfer` answers
`RETRY` once on the leader, `db-2`, and cluster health turns `DENIED` once while the run goes on:

```yaml
apiVersion: sim.chalkos.dev/v1alpha1
kind: Scenario
name: upgrade-order
clusters:
  - name: lab
    config: db.yaml
    nodes:
      - {name: db-1, facts: {member: true, leader: false}}
      - {name: db-2, facts: {member: true, leader: true}}
      - {name: db-3, facts: {member: true, leader: false}}
images:
  - name: acmedb-2
runs:
  - {name: upgrade, cluster: lab, kind: upgrade, image: acmedb-2}
hooks:
  - {hook: leader-transfer, on: db-2, answers: [RETRY, OK]}
health:
  - {answer: DENIED LAGGING db-3 is behind, from: boot db-3, lasting: 10s}
expect:
  - waves: {run: upgrade, is: [[db-1], [db-3], [db-2]]}
  - called: {hook: leader-transfer, on: db-2, times: 2, before: reboot db-2}
  - order: [reboot db-3, run upgrade paused, run upgrade resumed, reboot db-2]
  - run: {name: upgrade, state: Succeeded}
golden: upgrade-order.golden
```

Each node has a `config`, the YAML or JSON file of its documents, and `facts`, which its flavor's
facts hook answers. A hook's `answers` on a node come in order, and the last one repeats:
`OK [message]`, `RETRY [delay [message]]`, `DENIED REASON [message]`, `FAILED [message]` or
`HANG`, which never answers. A hook without answers answers `OK`. An answer or a health entry can
hold in a window, `from` a time or an event such as `boot db-3`, for `lasting` or `until` another.
A run's `kind` is `upgrade`, `reboot` of its one node, `deliver`, `rollback`, `rotate` of its
`target`, the material or group whose materials the image's `chalkos.secrets` declares, or
`bring-up`, which brings the cluster up from nothing through the descriptor's `bootstrap` and
`join`, with no node holding materials at the start. Each entry
of `expect` states one fact about the run.

The trail is the waves the run planned, each line the run says, and the state it ended in. This is
`sim/upgrade-order.golden`:

```text
wave 1: db-1
wave 2: db-3
wave 3: db-2
cluster: health OK
cluster: settle 1m: OK
db-1: installing acmedb-2, which it pulls from registry.test/acmedb-2
…
db-3: afterReboot action uncordon on db-3: OK ""
cluster: health DENIED acmedb/LAGGING "db-3 is behind"
run: paused: ClusterDegraded at a safe point (after db-3); resumes 1m after the cluster is healthy
cluster: health OK
cluster: settle 1m: OK
run: resumed
…
upgraded 3 nodes to acmedb-2
run Succeeded
```

The health hook's `DENIED` paused the run after `db-3`, and the run resumed once health stayed
`OK` for `settle`. When the nodes of a wave change at once, the lines of each node come together,
in the wave's order, so the trail is the same on every run.

A rotation's trail is each line the rotation says, each guard its finish waits for, and how it
ended. The simulation waits each wait in simulated time, so a `finishAfter` of ten minutes takes no
real time, and a guard that never passes ends the rotation after a bounded number of steps. The `chalktest` image's scenario of its rotation, as
[Orchestrate a flavor](orchestrate-a-flavor.md#rotations) declares it:

```yaml
runs:
  - {name: rotate, cluster: lab, kind: rotate, target: fixture}
hooks:
  - {hook: settle, on: node-1, answers: [RETRY 1s settling, OK settled]}
  - {hook: echo, on: node-2, answers: [OK recreate the Secret s1]}
golden: rotate.golden
```

Its golden trail ends with the wait of `finishAfter` and the finish:

```text
lab/fixture: every node applied the refresh phase
the finish waits for finishAfter: the old value is in use until 2000-01-01T00:10:21Z, 10m0s after the switch
lab/fixture: the finish phase
  node-1: hooks[0] settle on node-1: OK "settled"
…
rotation lab/fixture is finished: every holder has the new value only
```

### Model the hooks once

Scripted answers do not react to the run: a leader transfer does not move the leader, and health
does not follow the nodes that are down. A model does. It is a file of the flavor, written once,
with the state its hooks read and change, rules for how each hook answers, reactions to the nodes'
events, and invariants:

```yaml
apiVersion: sim.chalkos.dev/v1alpha1
kind: Model
flavor: acmedb
state:
  cluster: {leader: ""}
  node: {member: true, catchingUp: false}
hooks:
  facts:
    - facts: '{"member": node.member, "leader": cluster.leader == node.name}'
  leader-transfer:
    - when: 'cluster.leader != args.away'
    - set: {cluster.leader: 'nodes.filter(n, n.up && n.name != args.away)[0].name'}
  health:
    - when: 'nodes.exists(n, !n.up || n.catchingUp)'
      answer: DENIED LAGGING
events:
  boot:
    - set: {node.catchingUp: 'true'}
    - after: 20s
      set: {node.catchingUp: 'false'}
invariants:
  - name: quorum
    always: 'nodes.filter(n, n.up || n.faulted).size() * 2 > nodes.size()'
```

A scenario names it with `model: model.yaml` and sets the state its clusters start in, as
`state: {leader: db-2}`. It then scripts only what is special about it; a scripted answer replaces
the model's for the calls it matches. A `state` expectation checks the model's state at an event,
as `{cluster: lab, at: hook leader-transfer on db-2, expr: 'cluster.leader == "db-1"'}`.

### Explore faults

An exploration runs a scenario over many seeds. Each seed injects faults at the rates the scenario
gives, such as hooks that retry, boots that fall back, nodes that go down and executors that crash,
and every invariant must hold:

```yaml
explore:
  seeds: 1-64
  faults:
    hookRetry: 0.1
    fallsBack: 0.05
    down: {rate: 0.02, lasting: [10s, 5m]}
    crash: {rate: 0.05, resumeAfter: [0s, 10m]}
```

The test runs `chalksim explore` over `explore.seeds` of `chalkosLib.simulation`. A seed that
breaks an invariant shrinks to the fewest faults that still break it, written as a scenario file
that replays the failure; copy it into the scenarios to keep it as a regression test.
[Simulation files](../reference/simulation.md) lists every field, event, expectation and
invariant.

To write a golden file the first time, run chalksim with `--update`, read the file and keep it
when it is the run you want. `system.build.chalksim` presets the image's bundle:

```console
$ nix run .#nixosConfigurations.node.config.system.build.chalksim -- run --update sim
$ git add sim/upgrade-order.golden
```

## nix flake check runs the tests

Each image `mkImages` returns carries its tests as `tests`. `chalkos.lib.testsOf` collects them by
the images' names, and the extensions example's flake exports them as its checks:

```nix
checks.x86_64-linux = chalkos.lib.testsOf images;
```

`nix flake check` then builds every image's tests, along with the flake's other checks:

```console
$ nix flake check
evaluating flake...
checking flake output 'packages'...
checking derivation packages.x86_64-linux.node-metal...
derivation evaluated to /nix/store/074srcqyv18ccx6hx2bi3i509i90f9xb-chalkos-image.drv
checking flake output 'nixosConfigurations'...
checking NixOS configuration 'nixosConfigurations.node-metal'...
checking flake output 'checks'...
checking derivation checks.x86_64-linux.node-metal...
derivation evaluated to /nix/store/gzf2c16shp7qavf32rj28b9rryh8p8w6-chalkos-tests.drv
running 2 flake checks...
building '/nix/store/s3qr7ib2r3hh32bs9vvhpk3v6y7g4bpq-chalkos-test-results.drv'...
building '/nix/store/gzf2c16shp7qavf32rj28b9rryh8p8w6-chalkos-tests.drv'...
all checks passed!
```

To run one image's tests, build its check:

```sh
nix build .#checks.x86_64-linux.node-metal
```

The image's build runs no tests by default, and the tests change neither the image's content nor
its root hash. To make the build of an image fail when one of its tests fails, set
`chalkos.testsOnBuild` in its modules:

```nix
chalkos.testsOnBuild = true;
```

## A failing test shows what it got

A failing test fails its check with a `FAIL` line, and with a diff for each output whose files
differ from its golden files. Say `hardware.env.tmpl` renames `MODEL` to `SERVER_MODEL`.
`nix flake check` fails on `checks.x86_64-linux.node-metal` and shows the end of the log.
`nix log` prints all of it:

```console
$ nix log /nix/store/6yvb277n46dvsrb3klmzlhfrgymj6mj7-chalkos-tests.drv
FAIL hardware-server: output hardware differs from its golden files

test hardware-server, output hardware: the golden files differ from what it rendered:
diff -ruN /nix/store/vkkqfy6rabgxblk9gsbwbp3ban80mizz-hardware/hardware.env /nix/store/l9mvgkpb0q7xiwg0cgwzl9yxa13m01pa-chalkos-test-results/hardware-server/outputs/hardware/hardware.env
--- /nix/store/vkkqfy6rabgxblk9gsbwbp3ban80mizz-hardware/hardware.env	1970-01-01 00:00:01.000000000 +0000
+++ /nix/store/l9mvgkpb0q7xiwg0cgwzl9yxa13m01pa-chalkos-test-results/hardware-server/outputs/hardware/hardware.env	1970-01-01 00:00:01.000000000 +0000
@@ -1,3 +1,3 @@
 VENDOR="Supermicro"
-MODEL="SYS-E300-9D"
+SERVER_MODEL="SYS-E300-9D"
 ASSET_TAG="HL-0042"
to take what it rendered, with DIR the directory of chalkos.tests.hardware-server.outputs.hardware:
  rm -r DIR && cp -r --no-preserve=mode /nix/store/l9mvgkpb0q7xiwg0cgwzl9yxa13m01pa-chalkos-test-results/hardware-server/outputs/hardware DIR && git add DIR
```

When the new file is the one the unit should get, run the command that follows its diff, with
`DIR` the golden directory, here `tests/server/hardware`. Each test that names the directory then
compares with the new file.

Say a test `hardware-no-model` gives the `Hardware` the misspelled `modle` and expects the config
accepted, and `hardware-new-asset-tag` sets `effects = [ ]`. Each gets one line, with what the
test expected and what it got:

```text
FAIL hardware-new-asset-tag: effects differ: expected [], got ["hardware-info"]
FAIL hardware-no-model: refusals differ: expected [], got [{"kind":"","name":"","path":"","message":"Hardware \"hardware\": - at '/spec': additional properties 'modle' not allowed\n- at '/spec': missing property 'model'"}]
```

An effect's `when` that cannot be evaluated fails no test. The summary and the log show it as a
`WARN` line, and `result/<test>/warnings` holds it.

## Check that it worked

Run the checks of the flake:

```sh
nix flake check
```

It ends with `all checks passed!`. After
`nix build .#nixosConfigurations.node-metal.config.system.build.chalkosTestResults`,
`result/summary.txt` lists a `PASS` line for each test, the extension's among them.

## What next

- [React to changes](react-to-changes.md) for the effects a change takes.
- [Validate config with a program](validate-config.md) for the refusals a validator gives.
- [Orchestrate a flavor](orchestrate-a-flavor.md) for the descriptor an orchestration test runs.
- [Test and roll out an image](test-and-roll-out.md) takes the tested image to the nodes.
- The [extension API](../reference/extension-api.md#chalkostests) for every field of a test.
