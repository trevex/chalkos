---
title: "Simulation files"
description: "The fields of chalksim's scenario and model files, their triggers, events, expectations and invariants, and the chalksim command"
---

# Simulation files

This page is for flavor authors who write chalksim scenarios and models. It lists every field of a
scenario file and a model file, the events a trigger can select, the expectations a scenario can
state, the invariants every simulation checks, and the `chalksim` command.
[Test orchestration](../build/test-an-extension.md#test-orchestration) shows them at work.

Both files are YAML or JSON with `apiVersion: sim.chalkos.dev/v1alpha1`. chalksim decodes them
strictly: an unknown field, a duplicate key, a second document or a field of the wrong type is an
error that names its line. Relative paths in a file are relative to the file's directory.

## Scenario { #scenario }

A scenario has `kind: Scenario` and these fields:

| Field | Meaning |
| --- | --- |
| `name` | The scenario's name, which failures and failure files use. |
| `bundle` | The directory of the bundle under test, `orchestration.json`, `hooks.json` and, for a rotation, `secrets.json`. chalksim's `--bundle` gives it to a scenario that names none. |
| `model` | The flavor's [model file](#model). |
| `clusters` | The simulated [clusters](#clusters). |
| `images` | The [images](#images) the nodes run or a run gives them. |
| `runs` | The engine [runs](#runs). |
| `hooks` | Scripted [answers](#answers) of hooks. |
| `health` | Scripted answers of the descriptor's cluster health hooks, as [health](#health) entries. |
| `faults` | What goes wrong with the nodes, as [faults](#faults). |
| `expect` | The [expectations](#expectations) the simulation must show. |
| `golden` | The file of the runs' trails. `--update` rewrites it. |
| `disable` | Built-in [invariants](#invariants) turned off, each name with the reason why. |
| `stall`, `horizon` | How long a run may change nothing, 1h by default, and how long it may take to end, 48h by default. |
| `boot`, `latency` | A reboot's boot time and a request's latency, as a duration or a range `[30s, 90s]`, drawn from the seed. Both are none by default, and `[30s, 90s]` and `[1ms, 40ms]` in an exploration. |
| `explore` | Makes the scenario an [exploration](#exploration). |

### Clusters { #clusters }

| Field | Meaning |
| --- | --- |
| `name` | The cluster's name. A node belongs to one cluster. |
| `image` | The image every node runs unless it names its own; without it, an image of the bundle under test without facts. |
| `config` | The file of the documents every node runs and is given, unless it names its own. |
| `state` | The model's state of the cluster, beside the model's defaults. |
| `from` | The file of a run record, as chalkctl keeps it, that the cluster starts as: its nodes hold the record's fence and the images its upgrade staged, activated or booted, and the store of the record's executor keeps it. A run with `resume` set to the cluster's name continues the record, with the record's executor, kind, image, nodes and flags unless it sets them. |
| `nodes` | The nodes: each a `name`, or a `group` of `count` nodes named by the format `name`, as `{name: "w%03d", count: 200}`, which share the entry's other fields. |

A node entry also takes `image`, `config`, `running` (the file of the documents it runs when they
differ from `config`), `facts` (what its facts hook answers without a model), `hookFacts` (facts by
hook, in place of `facts`), `state` (the model's state of the node) and `materials` (the
materials it holds at the start, which `node.materials` reads; a delivery of materials replaces
them):

```yaml
nodes:
  - name: cp-1
    materials:
      storeVersion: 3          # cluster: the scenario's cluster by default
      materials:
        ca: {type: x509-ca, key: true, notAfter: 2036-12-01T00:00:00Z}
        encryptionKey: {type: named-symmetric-key, keyName: k-3, accepted: 1}
  - name: w-1                  # holds no materials
```

A material's `digest` defaults to the SHA-256 of its name and type.

### Images { #images }

| Field | Meaning |
| --- | --- |
| `name` | The image's name. |
| `bundle` | The directory of the image's bundle when it is not the bundle under test. |
| `facts` | The image's flavor facts, which a descriptor reads as `node.image`. |
| `root` | The image's root hash in hex, which a reboot's trail prints; the SHA-256 of the name by default. |

### Runs { #runs }

| Field | Meaning |
| --- | --- |
| `name` | The run's name. |
| `cluster` | The cluster it runs on. |
| `executor` | The executor that runs it, as one chalkctl process; the run's name by default. |
| `kind` | `upgrade`, `reboot` of its one node, `disrupt` of its one node, `deliver`, `rollback`, `rotate` of its `target`, or `bring-up`, which brings the cluster up from nothing through the descriptor's `bootstrap` and `join`. A rotation and a bring-up run against nodes of their own, which the scenario's answers on a node script; triggers, models and faults do not reach them. |
| `image` | The image an upgrade gives the nodes. |
| `nodes` | The nodes the run changes; every node of the cluster by default. |
| `target` | The material or group a rotation rotates. |
| `handOver` | What the infrastructure does with the node a disruption hands it, which a `disrupt` run needs: `do` is `reboot` (the node reboots in place), `keep` (it keeps its boot, as after a live migration) or `withdraw` (the request was withdrawn before approval, so nothing is handed over); `for` is how long `HandOver` waits before it returns. A reboot's downtime is the scenario's `boot` time, so `for: 1m` with a `boot` of 5m returns while the node is still down. A resumed run's `HandOver` waits for the interruption its run started and does not start another. |
| `at` | When the run starts, a [trigger](#triggers); at once by default. |
| `flags` | `maxUnavailable`, `allowDisruption`, `allowDegraded`, `maxPause`, `timeout`, `until` and `set`, as the command's flags. |
| `stop` | Asks the run to stop at its next safe point, as Ctrl-C does. |
| `crash` | Kills the run's executor at that instant: its view refuses every call, its store keeps nothing it saves after, and its context ends. |
| `leaseLapses` | Makes the run's lease fail from then on. |
| `resume` | Names the run this one resumes from the record its executor's store kept, as `--resume` does. The fields it leaves out are the resumed run's. |
| `store` | `own`, an executor's own store, the default, or `shared`, the cluster's, whose runs take the cluster's run lock in turn. |

### Answers { #answers }

A `hooks` entry scripts a hook's answers on the node `on`, or any node, for calls for `target`, or
any. Its `answers` come in order on each node, and the last one repeats: `OK [message]`,
`RETRY [delay [message]]`, `DENIED REASON [message]`, `FAILED [message]` or `HANG`, which never
answers. The entry holds in a window: `from` a trigger, at the start by default, for `lasting` or
`until` another trigger. When entries overlap, the latest one wins, and a scripted answer replaces
the model's.

### Health { #health }

A `health` entry answers every cluster health hook of the descriptors, on whichever node the
engine asks: `answer`, or `answers` in order on each node. It holds in a window as an answer does.

### Faults { #faults }

| `do` | Effect on `node` |
| --- | --- |
| `down` | The node is unreachable while it keeps running; with `from`, from that executor alone. |
| `bootFails` | Its boots come up unhealthy. |
| `fallsBack` | A boot into an activated image comes up on the image it ran. |
| `bootHangs` | A boot never comes up. |
| `loseAnswers` | The answers of its next `count` calls are lost after it took them. |
| `unreached` | Its next `count` calls do not reach it. |
| `slowPull` | An upgrade's pull takes `lasting`. |
| `deactivateFails` | DeactivateImage fails. |

A fault takes effect `at` a trigger and ends after `lasting`; without `lasting`, it holds.

## Triggers and events { #triggers }

A trigger is a virtual time since the start, as `90s`, or an event selector with an optional
delay, as `reboot db-1 +10s`. `#n` picks the nth event the selector matches: `reboot db-1#2` is
db-1's second reboot. A trigger that never fires is a failure of the scenario.

| Selector | Event |
| --- | --- |
| `stage N`, `activate N`, `deactivate N`, `pull N` | A node took an upgrade's call. |
| `reboot N`, `boot N`, `fallback N`, `hang N` | A node went down for a reboot, came up on what boots next or on its previous image, or never came up. The interruption of a `handOver` that reboots is a reboot too. |
| `apply N`, `confirm N`, `rollback-config N` | A node took a config call. |
| `hook H [on N] [for T][: RESULT]` | A hook answered, as `hook quorum on db-2: DENIED`. `RESULT` matches the answer's first words. |
| `run R started`, `paused`, `resumed`, `stopped`, `failed`, `succeeded`, `fenced`, `rolled-back` | A run's record changed state. |
| `run R wave K`, `run R stage S` | A run started a wave or a stage. |
| `run R handed over N` | A disruption called `HandOver` for its node. The event comes before the interruption starts, and also for `withdraw`, which hands nothing over. |
| `down N`, `up N` | A fault took a node down or brought it up. |
| `crash E`, `resume R` | An executor crashed, or a run was resumed. |

A node name in a selector may be left out to match any node: `reboot` is any node's reboot.

## Expectations { #expectations }

Each entry of `expect` has one of these fields:

| Field | Holds when |
| --- | --- |
| `called` | Calls of `hook` happened, on `on`, for `target`, with `args` among their arguments and an answer that begins with `result`, `before` or `after` a trigger; `times` of them when set. A replayed call is not counted. |
| `notCalled` | No such call happened. |
| `order` | Events of the selectors happened in this order, other events between them. |
| `waves` | The run planned these waves, `is`, for its `stage`, its first by default. |
| `rebooted` | Exactly these nodes rebooted. |
| `notRebooted` | None of these nodes rebooted. |
| `released` | Exactly these nodes were held by a run and released. |
| `run` | The run `name` ended in `state`, with `reason`, `resumed` and `open` when set. |
| `record` | The field at `path` of the run's final record, as `plan[0].nodes.db-2.state`, `is` the value. |
| `trail` | The run's trail `has` lines that begin so, in this order. |
| `within` | The run ended within `ends` of its start. |
| `state` | The CEL `expr` over the cluster's model state is true at the end, or `at` a trigger's event. It sees `cluster`, `nodes` (their state and `name`) and `now`. |

In Go, `sim.Called("drain").On("db-1").Times(1)`, `sim.Order(...)`, `sim.RunEnds(...)` and the
others build the same expectations, and `Result.Expect` checks them.

## Model { #model }

A model has `kind: Model`. It is a hypothesis about how the flavor's hooks behave, written once
and used by every scenario of the flavor.

| Field | Meaning |
| --- | --- |
| `flavor` | The flavor, which must be the bundle's. |
| `state` | The state of the `cluster` and of each `node`, with its defaults. |
| `hooks` | Each hook's rules, tried in order: the first whose `when` holds answers with `answer` (`OK` by default) followed by the value of `message`, gives a facts hook's `facts`, and `set`s fields of `cluster.`, `node.` or `target.`. A hook with no rule that holds answers as without a model. |
| `events` | Reactions by event kind, as `reboot` or `boot`: each whose `when` holds `set`s fields, `after` a delay when set. |
| `let` | Named expressions the others use; one may not use another. |
| `invariants` | Each a `name` and `always`, which must hold after every event, or `sometimes`, which an exploration wants to see hold once. |
| `holdState` | Whether a node is held by a run, as `node.drained`, for the `noOrphanHolds` invariant. |

The expressions are CEL. They see `cluster`; `node`, the node a hook runs on or the event is of;
`target`, the node a call is for; `args` and `attempt`, the call's; `nodes`, every node of the
cluster; `run`, the cluster's run under way, with `state` and `kind`; `now`, the virtual time
since the start; and each `let`. A node is its state and the built-ins `name`, `up`, `rebooting`,
`faulted`, `image`, `staged`, `config` and `trial`.

## Exploration { #exploration }

An exploration runs a scenario over many seeds, each injecting faults at the rates of
`explore.faults`. Every decision is keyed by the seed and a stable name of its point, so the
order of goroutines does not change it. An exploration checks invariants, not expectations.

| Field | Meaning |
| --- | --- |
| `seeds` | The seeds, as `1-64` or `1,5,9-12`; `1-64` by default. |
| `schedules` | Runs each seed that many times: different histories of one outcome are logged as schedule-sensitive, different outcomes fail. |
| `horizon` | Replaces the scenario's. |
| `faults` | The rates below. |
| `only` | The decisions that may fire, by key, as a shrunk failure keeps them. |
| `crashAt`, `resumeAfter` | `every` adds a crash sweep: a run per side effect of a clean run, whose executor crashes right after the node took it and is resumed after each wait. |

| Rate | Per | Injects |
| --- | --- | --- |
| `down: {rate, lasting}` | node and virtual minute | A node down for a drawn time. |
| `bootFails`, `fallsBack`, `bootHangs` | reboot | A boot that comes up unhealthy, on the previous image, or never. |
| `loseAnswers` | side effect | A lost answer. |
| `hookRetry`, `hookDenied`, `hookFailed`, `hookHang` | hook call the scenario does not script | `RETRY`, `DENIED`, `FAILED` or `HANG`. |
| `healthFlap: {rate, lasting}` | virtual minute | Every cluster health hook answers `DENIED` for a drawn time. |
| `crash: {rate, resumeAfter}` | side effect | The executor crashes, and its run is resumed after a drawn wait. |

A failing seed shrinks: chalksim reruns it with fewer of the faults that fired and fewer nodes in
the groups while the same invariant still breaks, and writes the result to
`testdata/failures/<name>-<seed>.yaml`, a scenario of that seed whose `only` names the faults
that fire.

## Invariants { #invariants }

Every simulation checks these after every event, and reports a break as a failure. `disable`
turns one off by name.

| Invariant | Holds when |
| --- | --- |
| `progress` | A run that is neither ended nor paused changes its record, a node, or says a line of a new kind at least once per `stall`. A run that breaks it is stopped. |
| `terminates` | Every run ends within `horizon` of its start. A run that breaks it is stopped. |
| `deadlock` | The simulation never blocks with nothing left to wake it. |
| `maxUnavailable` | The nodes a run has taken at once, from their hold until they are up again, are of one wave. |
| `deadExecutors` | No request reaches a node from an executor after its crash. |
| `noOrphanHolds` | Once every run ended, each node with an activated image that did not boot, an open config trial, or a hold the model's `holdState` sees, is named in a run's record. |
| `fences` | The fences of the side effects each node accepts never go down. |

A model's `always` invariants are checked as well.

## chalksim { #chalksim }

```text
chalksim run [--bundle DIR] [--model FILE] [--goldens DIR] [--update] [-v] SCENARIO|DIR...
chalksim explore [--bundle DIR] [--model FILE] [--seeds A-B] SCENARIO|DIR...
chalksim check [--bundle DIR] [--model FILE] SCENARIO|DIR...
```

`run` simulates each scenario and checks its expectations, golden file and invariants; it skips
explorations. `explore` runs each exploration over its seeds or `--seeds`. `check` decodes and
validates alone. A directory stands for every scenario file under it. `--model` replaces the
scenarios' model, `--goldens` is the directory their golden files are relative to, and `--update`
rewrites golden files.

An image declares its simulations with `chalkosLib.simulation { scenarios; model; goldens;
explore.seeds; }`, which `nix flake check` runs over the image's own bundle, and
`system.build.chalksim` is chalksim with that bundle preset. Go tests call `sim.Simulate`,
`sim.Explore`, `sim.Shrink` and `sim.CrashSweep` of `github.com/chalkos-dev/chalkos/pkg/sdk/sim`.

Sources: `pkg/sdk/sim`, `pkg/sdk/simnode`, `pkg/sdk/sim/cmd` and `modules/node/runtime/tests.nix`.
