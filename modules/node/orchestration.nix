# The hooks of the image's flavor and its orchestration descriptor: chalkos.hooks names the hook
# programs, chalkos.nodeHooks those chalkd itself calls, and chalkos.orchestration tells fleet
# tools how to upgrade, reconfigure and rotate the materials of the flavor's nodes. A check
# derivation runs each program's Describe, checks the descriptor against them with chalkd
# orchestration check, and
# gives the image /etc/chalkos/hooks.json and /etc/chalkos/orchestration.json only when every check
# passes. Nothing it builds is read back into the evaluation.
{
  chalkosLib,
  config,
  lib,
  pkgs,
  ...
}:
let
  inherit (lib) mkOption types;
  inherit (config.chalkos) flavor hooks;
  cfg = config.chalkos.orchestration;
  deliveryCheck = config.chalkos.nodeHooks.deliveryCheck;
  declaredMaterials = config.chalkos.secrets.materials // config.chalkos.secrets.leaves;
  image = chalkosLib.internal.imageText config.chalkos.image.name;

  # types.attrs would give an option of it without a definition the value { }.
  celType = types.addCheck types.attrs (v: v ? __cel) // {
    name = "cel";
    description = "CEL expression, as chalkosLib.cel \"…\" gives it";
    emptyValue = { };
  };
  # An argument: CEL, or a Nix value, which the descriptor gives as its CEL literal.
  argType = types.either celType (
    types.oneOf [
      types.bool
      types.int
      types.str
      (types.listOf types.anything)
      (types.attrsOf types.anything)
    ]
    // {
      description = "CEL expression or a bool, integer, string, list or attribute set";
    }
  );
  literal = v: if lib.isAttrs v && v ? __cel then v.__cel else builtins.toJSON v;
  inherit (chalkosLib.types) duration;
  onType = types.either (types.enum [ "target" ]) (
    types.addCheck (types.attrsOf celType) (
      v:
      lib.attrNames v == [ "anyOf" ]
      ||
        lib.attrNames v == [
          "each"
        ]
    )
    // {
      description = "chalkosLib.on.anyOf or chalkosLib.on.each of a CEL expression";
    }
  );
  # A hook given where a step goes, as health.node takes them, is a step that calls it.
  hookValue = types.addCheck types.attrs (v: v ? program && v ? name);
  stepOptions = {
    hook = mkOption {
      type = types.str;
      description = "The hook the step calls, which `chalkos.hooks.<name>.on` sets.";
    };
    on = mkOption {
      type = types.nullOr onType;
      default = null;
      description = "Where the step runs: `chalkosLib.on.target`, `on.anyOf` or `on.each` of a CEL expression; a node health hook runs on the booting node and takes none.";
    };
    when = mkOption {
      type = types.nullOr celType;
      default = null;
      description = "The targets the step runs for; every target when null.";
    };
    args = mkOption {
      type = types.attrsOf argType;
      default = { };
      description = "The hook's arguments by name: CEL, or a Nix value, which the hook gets as it is.";
    };
    completion = mkOption {
      type = types.bool;
      default = false;
      description = "Whether an afterReboot action runs also after a run stopped or failed.";
    };
    disruptive = mkOption {
      type = types.nullOr (
        types.submodule {
          options = {
            when = mkOption {
              type = celType;
              description = "When the gate disrupts, and passes only with --allow-disruption.";
            };
            reason = mkOption {
              type = celType;
              description = "Why, CEL that gives a string.";
            };
          };
        }
      );
      default = null;
      description = "The condition under which a gate passes only with --allow-disruption, and why.";
    };
    done = mkOption {
      type = types.listOf types.str;
      default = [ ];
      description = "Reasons a DENIED answer counts as OK with.";
    };
    maxParallel = mkOption {
      type = types.ints.positive;
      default = 1;
      description = "How many calls of an `on.each` step run at once.";
    };
  };
  stepType = types.coercedTo hookValue (h: { hook = h.name; }) (
    types.submodule { options = stepOptions; }
  );
  # A finish guard is a read-hook step with what the finish does while it holds.
  finishGuardType = types.submodule {
    options = stepOptions // {
      expectWithin = mkOption {
        type = types.nullOr duration;
        default = null;
        description = "How long after the refresh was applied the guard usually passes; past it the guard is reported overdue, and still holds.";
      };
      timeout = mkOption {
        type = types.nullOr duration;
        default = null;
        description = "How long one call of the hook may take; one minute when null. A call that runs out of time holds the guard as unanswered.";
      };
      refreshOnRetry = mkOption {
        type = types.bool;
        default = false;
        description = "Whether a RETRY runs the rotation's `refresh` again, at most once per `--timeout`.";
      };
      overridable = mkOption {
        type = types.bool;
        default = true;
        description = "Whether `--finish-now` and `spec.rotate.finishNow` pass the guard. Set it to false for a guard that keeps data readable.";
      };
    };
  };
  finishGuardJSON =
    g:
    stepJSON g
    // nonEmpty {
      inherit (g) expectWithin timeout;
      refreshOnRetry = if g.refreshOnRetry then true else null;
      overridable = if g.overridable then null else false;
    };
  steps =
    description:
    mkOption {
      type = types.listOf stepType;
      default = [ ];
      inherit description;
    };
  phaseType = types.submodule {
    options = {
      gates = steps "Read hooks that must answer OK before the phase goes on.";
      actions = steps "Hooks the phase runs after its gates.";
      timeout = mkOption {
        type = types.nullOr duration;
        default = null;
        description = "How long the phase's gates are retried.";
      };
      onTimeout = mkOption {
        type = types.nullOr (
          types.enum [
            "pause"
            "fail"
          ]
        );
        default = null;
        description = "What a timeout does: pause the run or fail the node; fail when null. Only beforeReboot, beforeDelivery and ready pause, ready with a `timeout`: its pause holds the rebooted node on its new image.";
      };
      expectDegraded = mkOption {
        type = types.nullOr (
          types.submodule {
            options = {
              when = mkOption {
                type = celType;
                description = "The cluster health results that do not pause the run.";
              };
              for = mkOption {
                type = duration;
                description = "For how long from the phase's start to the end of the node's settle.";
              };
            };
          }
        );
        default = null;
        description = "The degradation the phase causes.";
      };
    };
  };
  optionalStep =
    description:
    mkOption {
      type = types.nullOr stepType;
      default = null;
      inherit description;
    };
  rotationType = types.submodule {
    options = {
      each = mkOption {
        type = types.nullOr celType;
        default = null;
        description = "The nodes that take each phase one at a time, in the order chalkctl passes them; every node when null.";
      };
      before = optionalStep "A read hook that must answer OK on a node before its turn.";
      gate = optionalStep "A read hook that must answer OK on a node after its turn before the node counts and the next one's turn comes.";
      hooks = steps "Hooks that run on a node in its turn after its materials are delivered, in each phase that changes them.";
      refresh = optionalStep "A hook that runs on `on.anyOf` or `on.each` once every node applied the refresh phase.";
      finishAfter = mkOption {
        type = types.nullOr celType;
        default = null;
        description = "CEL over cluster and rotation that gives a duration: the finish waits that long after the switch. It is evaluated at the time of each call.";
      };
      finishGuards = mkOption {
        type = types.attrsOf finishGuardType;
        default = { };
        description = "Read hooks on `on.anyOf` or `on.each` that the finish waits for, by a name in camel case: each passes once its hook answers OK. RETRY and DENIED hold it, as does a hook that does not answer; none of them fails the rotation.";
      };
    };
  };
  rotationJSON =
    r:
    let
      opt = s: if s == null then null else stepJSON s;
    in
    nonEmpty {
      each = if r.each == null then null else r.each.__cel;
      before = opt r.before;
      gate = opt r.gate;
      hooks = map stepJSON r.hooks;
      refresh = opt r.refresh;
      finishAfter = if r.finishAfter == null then null else r.finishAfter.__cel;
      finishGuards = lib.mapAttrs (_: finishGuardJSON) r.finishGuards;
    };
  waveType = types.submodule {
    options = {
      select = mkOption {
        type = celType;
        description = "The nodes of the wave that no earlier wave took.";
      };
      maxParallel = mkOption {
        type = types.nullOr types.ints.positive;
        default = null;
        description = "How many of the wave's nodes change at once; the run's --max-unavailable when null.";
      };
      when = mkOption {
        type = types.nullOr celType;
        default = null;
        description = "CEL over change; the wave is skipped for a run it does not hold for.";
      };
    };
  };
  waveJSON =
    w:
    nonEmpty {
      select = w.select.__cel;
      inherit (w) maxParallel;
      when = if w.when == null then null else w.when.__cel;
    };
  bootstrapType = types.submodule {
    options = {
      select = mkOption {
        type = celType;
        description = "The nodes that may bootstrap the cluster; the first of them by name does.";
      };
      actions = steps "The hooks that initialize the cluster on that node.";
      done = mkOption {
        type = types.listOf types.str;
        default = [ ];
        description = "Reasons a DENIED answer of an action counts as a cluster initialized already with.";
      };
      clusterId = mkOption {
        type = celType;
        description = "CEL over `steps`, each action's answer by hook, that gives the cluster's ID, which the secrets file records.";
      };
      clusterIdOf = mkOption {
        type = types.nullOr celType;
        default = null;
        description = "CEL over a running `node` that gives the ID of the cluster it runs, which chalkctl compares with the recorded one.";
      };
    };
  };
  joinType = types.submodule {
    options = {
      order = mkOption {
        type = types.listOf waveType;
        default = [ ];
        description = "The waves in which nodes join, as `order`'s.";
      };
      joined = mkOption {
        type = celType;
        description = "CEL over `node` and `role` that holds once a node joined.";
      };
      countsForQuorum = mkOption {
        type = types.nullOr celType;
        default = null;
        description = "CEL over `node` and `role`: whether a joining node counts for quorum.";
      };
      expectDegraded = mkOption {
        type = types.nullOr (
          types.submodule {
            options = {
              when = mkOption {
                type = celType;
                description = "The cluster health results a join does not pause for.";
              };
              for = mkOption {
                type = duration;
                description = "For how long.";
              };
            };
          }
        );
        default = null;
        description = "The degradation a join causes.";
      };
      endpoints = mkOption {
        type = types.nullOr celType;
        default = null;
        description = "CEL over `cluster` that gives the names of the Endpoint documents that must answer before a wave's materials go out.";
      };
      timeout = mkOption {
        type = types.nullOr duration;
        default = null;
        description = "How long a node has to join; 20m when null.";
      };
    };
  };
  ruleType = types.submodule {
    options = {
      name = mkOption {
        type = types.str;
        description = "The rule's name.";
      };
      rule = mkOption {
        type = celType;
        description = "CEL that must hold.";
      };
      message = mkOption {
        type = celType;
        description = "CEL that gives the message of a run the rule refuses.";
      };
    };
  };
  hookRef = mkOption {
    type = types.nullOr hookValue;
    default = null;
    description = "A hook of `chalkos.hooks`, such as `config.chalkos.hooks.facts`.";
  };
  nonEmpty = lib.filterAttrs (
    _: v:
    !(lib.elem v [
      null
      [ ]
      { }
    ])
  );
  stepJSON =
    s:
    nonEmpty {
      inherit (s) hook done;
      on = if s.on == null || s.on == "target" then s.on else lib.mapAttrs (_: e: e.__cel) s.on;
      when = if s.when == null then null else s.when.__cel;
      args = lib.mapAttrs (_: literal) s.args;
      completion = if s.completion then true else null;
      disruptive =
        if s.disruptive == null then
          null
        else
          {
            when = s.disruptive.when.__cel;
            reason = s.disruptive.reason.__cel;
          };
      maxParallel = if s.maxParallel == 1 then null else s.maxParallel;
    };
  # An operation's step: a hook step's on and args, the issue step's subject and validity and the
  # render step's values as CEL, a Nix value as its CEL literal.
  opStepJSON =
    s:
    removeAttrs s [
      "on"
      "args"
      "issue"
      "render"
    ]
    // lib.optionalAttrs (s ? on) {
      on = if lib.isAttrs s.on then lib.mapAttrs (_: e: e.__cel) s.on else s.on;
    }
    // lib.optionalAttrs (s ? args && s.args != { }) { args = lib.mapAttrs (_: literal) s.args; }
    // lib.optionalAttrs (s ? issue) {
      issue = s.issue // {
        subject = lib.mapAttrs (_: literal) s.issue.subject;
        validity = literal s.issue.validity;
      };
    }
    // lib.optionalAttrs (s ? render) {
      render = s.render // {
        values = lib.mapAttrs (_: literal) s.render.values;
      };
    };
  operationJSON =
    o:
    nonEmpty {
      inherit (o) help;
      cli = if o.cli or false then true else null;
      args = if (o.args.properties or { }) == { } then null else o.args;
      derivesFrom = o.derivesFrom or [ ];
      steps = map opStepJSON o.steps;
    };
  ruleJSON = r: {
    inherit (r) name;
    rule = r.rule.__cel;
    message = r.message.__cel;
  };
  descriptor = nonEmpty {
    apiVersion = "orchestration.chalkos.dev/v1alpha1";
    inherit flavor;
    facts = if cfg.facts == null then null else { hook = cfg.facts.name; };
    plan = if cfg.plan == null then null else { hook = cfg.plan.name; };
    changes = lib.mapAttrs (_: e: e.__cel) cfg.changes;
    roles = lib.mapAttrs (_: e: e.__cel) cfg.roles;
    inherit (cfg) coordinator member holdNote;
    messages = nonEmpty cfg.messages;
    order = map (
      w:
      nonEmpty {
        select = w.select.__cel;
        inherit (w) maxParallel;
        when = if w.when == null then null else w.when.__cel;
      }
    ) cfg.order;
    health =
      if cfg.health == null then
        null
      else
        nonEmpty {
          node = map stepJSON cfg.health.node;
          cluster = map stepJSON cfg.health.cluster;
          expect = if cfg.health.expect == null then null else cfg.health.expect.__cel;
          inherit (cfg.health) settle interval;
          tolerate = nonEmpty cfg.health.tolerate;
        };
    phases = lib.mapAttrs (
      _: p:
      nonEmpty {
        gates = map stepJSON p.gates;
        actions = map stepJSON p.actions;
        inherit (p) timeout onTimeout;
        expectDegraded =
          if p.expectDegraded == null then
            null
          else
            {
              when = p.expectDegraded.when.__cel;
              inherit (p.expectDegraded) for;
            };
      }
    ) cfg.phases;
    constraints = map ruleJSON cfg.constraints;
    consistency = map ruleJSON cfg.consistency;
    commands = if cfg.commands.names == [ ] then null else { inherit (cfg.commands) names; };
    operations = lib.mapAttrs (_: operationJSON) cfg.operations;
    rotations = lib.mapAttrs (_: rotationJSON) cfg.rotations;
    bootstrap =
      if cfg.bootstrap == null then
        null
      else
        nonEmpty {
          select = cfg.bootstrap.select.__cel;
          actions = map stepJSON cfg.bootstrap.actions;
          inherit (cfg.bootstrap) done;
          clusterId = cfg.bootstrap.clusterId.__cel;
          clusterIdOf = if cfg.bootstrap.clusterIdOf == null then null else cfg.bootstrap.clusterIdOf.__cel;
        };
    join =
      if cfg.join == null then
        null
      else
        nonEmpty {
          order = map waveJSON cfg.join.order;
          joined = cfg.join.joined.__cel;
          countsForQuorum = if cfg.join.countsForQuorum == null then null else cfg.join.countsForQuorum.__cel;
          expectDegraded =
            if cfg.join.expectDegraded == null then
              null
            else
              {
                when = cfg.join.expectDegraded.when.__cel;
                inherit (cfg.join.expectDegraded) for;
              };
          endpoints = if cfg.join.endpoints == null then null else cfg.join.endpoints.__cel;
          inherit (cfg.join) timeout;
        };
    inherit (cfg) flags maxNodes;
    status = nonEmpty {
      hook = if cfg.status.hook == null then null else cfg.status.hook.name;
      admin = if cfg.status.admin == null then null else cfg.status.admin.name;
      columns = map (c: {
        inherit (c) name;
        value = c.value.__cel;
      }) cfg.status.columns;
    };
  };
  descriptorJSON = builtins.toJSON descriptor;

  # What is wrong with the hooks and the descriptor before any build.
  problems =
    lib.optional (
      hooks != { } && flavor == null
    ) "chalkos.hooks is set, but ${image} carries no flavor; set chalkos.flavor in the flavor's module"
    ++
      lib.optional (cfg != null && flavor == null)
        "chalkos.orchestration is set, but ${image} carries no flavor; set chalkos.flavor in the flavor's module"
    ++ lib.mapAttrsToList (name: _: "chalkos.hooks.${name}: give it a program") (
      lib.filterAttrs (_: h: h.program == null) hooks
    )
    ++ lib.concatLists (
      lib.mapAttrsToList (
        name: h:
        map (m: "chalkos.hooks.${name}.materials: ${m} is declared neither as a material nor as a leaf") (
          lib.filter (m: m != "node" && !(declaredMaterials ? ${m})) h.materials
        )
      ) hooks
    )
    ++ lib.optional (
      deliveryCheck != null && !(hooks ? ${deliveryCheck.name})
    ) "chalkos.nodeHooks.deliveryCheck names ${deliveryCheck.name}, which is no hook of chalkos.hooks";

  programs = lib.unique (lib.filter (p: p != null) (lib.mapAttrsToList (_: h: h.program) hooks));
  # Each distinct program describes itself once, into describe-<its index>.json.
  describeOf = p: "describe-${toString (lib.lists.findFirstIndex (q: q == p) null programs)}.json";
  hooksSpec = pkgs.writeText "chalkos-hooks-spec.json" (
    builtins.toJSON (
      lib.mapAttrs (_: h: {
        inherit (h)
          role
          sandbox
          materials
          ;
        program = if h.program == null then null else chalkosLib.internal.argv h.program;
        describe = describeOf h.program;
      }) hooks
    )
  );
  source = pkgs.writeText "chalkos-orchestration-source.json" descriptorJSON;
  # The image's declarations of materials, which an operation's issue step names.
  secrets = config.environment.etc."chalkos/secrets.json".source or null;
  envelope = builtins.toJSON {
    apiVersion = "hook.chalkos.dev/v1";
    method = "METHOD_DESCRIBE";
    callId = "build";
  };
  checked =
    pkgs.runCommand "chalkos-orchestration"
      {
        nativeBuildInputs = [ pkgs.buildPackages.chalkos.chalkd ];
      }
      ''
        mkdir describe
        ${lib.concatMapStrings (p: ''
          echo ${lib.escapeShellArg envelope} | ${lib.escapeShellArgs (chalkosLib.internal.argv p)} > describe/${describeOf p}
        '') programs}
        cd describe
        chalkd orchestration check --flavor ${lib.escapeShellArg flavor} --hooks ${hooksSpec} --out $out ${
          lib.optionalString (
            deliveryCheck != null
          ) "--delivery-check ${lib.escapeShellArg deliveryCheck.name}"
        } ${lib.optionalString (secrets != null) "--secrets ${secrets}"} ${
          lib.optionalString (cfg != null) source
        }
      '';
in
{
  options.chalkos.hooks = mkOption {
    description = ''
      The hooks of the image's flavor by name: programs built with `pkg/hook`. Their argument and
      facts schemas, effects and
      reasons come from each program's Describe when the image builds. A hook program runs in a
      transient unit with `sandbox` on top of chalkd's floor: no capabilities, no devices, a
      private /tmp and STATE hidden; the sandbox widens it, as with `CapabilityBoundingSet`,
      `DeviceAllow`, `PrivateTmp = false` or `BindReadOnlyPaths` of a path below STATE.
    '';
    default = { };
    type = types.attrsOf (
      types.submodule (
        { name, ... }:
        {
          options = {
            name = mkOption {
              type = types.str;
              default = name;
              readOnly = true;
              internal = true;
              description = "The hook's name.";
            };
            program = mkOption {
              type = types.nullOr chalkosLib.internal.commandType;
              default = null;
              description = "The hook program, built with pkg/hook, which serves every hook of its Describe.";
            };
            role = mkOption {
              type = types.enum [
                "reader"
                "operator"
                "admin"
                "node"
              ];
              default = "operator";
              description = "The role a caller of the hook needs; `node` is the other nodes' of the cluster, which the hook learns from the call's `peer`.";
            };
            sandbox = mkOption {
              type = types.attrsOf (
                types.oneOf [
                  types.bool
                  types.int
                  types.str
                  (types.listOf types.str)
                ]
              );
              default = chalkosLib.sandbox.hardened;
              description = "The program's systemd service settings, on top of chalkd's floor for hooks.";
            };
            materials = mkOption {
              type = types.listOf types.str;
              default = [ ];
              example = [
                "etcdCA"
                "node"
              ];
              description = ''
                Materials of `chalkos.secrets`, and `node` for the node's own certificate and key,
                that the hook program gets as its credentials `material_<material>.<file>`, as a
                unit of `chalkos.secrets.grantTo` does. chalkd copies them for the hook when it
                runs it.
              '';
            };
            on = mkOption {
              type = types.functionTo (types.functionTo types.attrs);
              readOnly = true;
              description = "`hooks.<name>.on <where> <step>` is a step that calls this hook.";
            };
          };
          config.on =
            where: step:
            step
            // {
              hook = name;
              on = where;
            };
        }
      )
    );
  };

  options.chalkos.nodeHooks.deliveryCheck = mkOption {
    type = types.nullOr hookValue;
    default = null;
    example = lib.literalExpression "config.chalkos.hooks.check-delivery";
    description = ''
      The hook of `chalkos.hooks` that chalkd calls before a delivery changes the node: config,
      materials or trust delivered to the running image, config for a staged or upgraded image,
      run from that image's store, and an install. The hook is a delivery check, as
      `hook.DeliveryCheck` builds one: it reads alone, takes the delivery as its arguments and runs
      2 minutes at most. `RESULT_OK` lets the delivery go on, `RESULT_DENIED` refuses it with the
      hook's reason, and `RESULT_RETRY` refuses it as busy (`chalkos.dev/DELIVERY_BUSY`), which
      chalkctl delivers again after the delay. A hook that fails refuses the delivery too.
    '';
  };

  options.chalkos.orchestration = mkOption {
    description = ''
      The flavor's orchestration descriptor: its roles, waves, health, phases, constraints,
      consistency rules, flags, plan hook and rotations, checked against `chalkos.hooks` when the image
      builds. Null for a flavor whose nodes the engine orchestrates without one.
    '';
    default = null;
    type = types.nullOr (
      types.submodule {
        options = {
          facts = hookRef // {
            description = "The hook whose facts are `node.status.<flavor>`, polled on each node once per engine step.";
          };
          plan = hookRef // {
            description = "The hook that splits a change into stages.";
          };
          changes = mkOption {
            type = types.attrsOf celType;
            default = { };
            description = "Fields over the running and desired config and image, `change.<flavor>.<name>`.";
          };
          roles = mkOption {
            type = types.attrsOf celType;
            default = { };
            description = "A node's roles: the names whose expression holds for it.";
          };
          coordinator = mkOption {
            type = types.nullOr types.str;
            default = null;
            description = "The role the engine treats as coordinator; `coordinator` when null.";
          };
          member = mkOption {
            type = types.nullOr types.str;
            default = null;
            description = "The role the engine treats as member; `member` when null.";
          };
          holdNote = mkOption {
            type = types.nullOr types.str;
            default = null;
            description = "How a held member stays, as `cordoned`.";
          };
          messages.noCoordinator = mkOption {
            type = types.nullOr types.str;
            default = null;
            description = "The error of a run that must hold a member through a coordinator the cluster lacks; %s is the member.";
          };
          order = mkOption {
            type = types.listOf (
              types.submodule {
                options = {
                  select = mkOption {
                    type = celType;
                    description = "The nodes of the wave that no earlier wave took.";
                  };
                  maxParallel = mkOption {
                    type = types.nullOr types.ints.positive;
                    default = null;
                    description = "How many of the wave's nodes change at once; the run's --max-unavailable when null.";
                  };
                  when = mkOption {
                    type = types.nullOr celType;
                    default = null;
                    description = "CEL over change; the wave is skipped for a run it does not hold for.";
                  };
                };
              }
            );
            default = [ ];
            description = "The waves of a run, in order.";
          };
          health = mkOption {
            type = types.nullOr (
              types.submodule {
                options = {
                  node = steps "Hooks chalkd runs on the booting node in its boot health check.";
                  cluster = steps "Hooks whose facts `expect` reads.";
                  expect = mkOption {
                    type = types.nullOr celType;
                    default = null;
                    description = "CEL over the cluster hooks' facts that holds for a healthy cluster.";
                  };
                  settle = mkOption {
                    type = types.nullOr duration;
                    default = null;
                    description = "How long the cluster stays healthy before a run goes on.";
                  };
                  interval = mkOption {
                    type = types.nullOr duration;
                    default = null;
                    description = "How often cluster health is polled.";
                  };
                  tolerate.maxUnhealthyNodes = mkOption {
                    type = types.nullOr types.ints.unsigned;
                    default = null;
                    description = "How many unhealthy nodes outside the current wave do not pause the run.";
                  };
                };
              }
            );
            default = null;
            description = "How the engine judges a node's boot and the cluster.";
          };
          phases = mkOption {
            type = types.attrsOf phaseType;
            default = { };
            description = "The phases by name: beforeReboot, ready, afterReboot, beforeDelivery and delivered; remove, which `chalkctl node remove` runs, and revoke, which runs for each revocation with `entry`, have actions alone.";
          };
          constraints = mkOption {
            type = types.listOf ruleType;
            default = [ ];
            description = "Rules over `cluster.nodes[i].after`, checked before a run and before each stage.";
          };
          consistency = mkOption {
            type = types.listOf ruleType;
            default = [ ];
            description = "Rules over every node's desired documents of a cluster.";
          };
          flags = mkOption {
            type = types.attrsOf (
              types.submodule {
                options = {
                  type = mkOption {
                    type = types.enum [
                      "bool"
                      "int"
                      "string"
                    ];
                    description = "The flag's type.";
                  };
                  default = mkOption {
                    type = types.oneOf [
                      types.bool
                      types.int
                      types.str
                    ];
                    description = "The flag's value without --set.";
                  };
                  help = mkOption {
                    type = types.str;
                    description = "What the flag does.";
                  };
                };
              }
            );
            default = { };
            description = "Run flags, set with `--set <flavor>.<name>=<value>`.";
          };
          status.hook = hookRef // {
            description = ''
              The read hook whose facts, of the display schema `status.chalkos.dev/v1`, are the
              flavor's section of `chalkctl status` and its tab on the console. It takes the
              reader role.
            '';
          };
          status.admin = hookRef // {
            description = ''
              A second status hook, of the admin role, for what readers must not see. chalkctl
              calls it with an admin certificate alone; the console always.
            '';
          };
          status.columns = mkOption {
            type = types.listOf (
              types.submodule {
                options = {
                  name = mkOption {
                    type = types.str;
                    description = "The column's name.";
                  };
                  value = mkOption {
                    type = celType;
                    description = "CEL over node.";
                  };
                };
              }
            );
            default = [ ];
            description = "Columns of chalkctl status.";
          };
          commands.names = mkOption {
            type = types.listOf types.str;
            default = [ ];
            description = ''
              The flavor's chalkctl commands: the first name is canonical, the others aliases, as
              `[ "acmedb" "adb" ]`. Each runs the flavor's operations, as
              `chalkctl adb rebalance`. A name of a chalkctl command fails the image's build.
            '';
          };
          operations = mkOption {
            type = types.attrsOf types.attrs;
            default = { };
            description = ''
              The flavor's operations by name, each a subcommand of its commands, as
              `chalkosLib.operation` gives it: its help, arguments and steps, checked when the image
              builds.
            '';
          };
          bootstrap = mkOption {
            type = types.nullOr bootstrapType;
            default = null;
            description = "How a cluster that the secrets file does not record as initialized is initialized on one node; it goes with `join`.";
          };
          join = mkOption {
            type = types.nullOr joinType;
            default = null;
            description = "How nodes join an initialized cluster, in waves, each released its materials; it goes with `bootstrap`.";
          };
          rotations = mkOption {
            type = types.attrsOf rotationType;
            default = { };
            description = ''
              What the rotations of the flavor's materials do, by the material or group of
              `chalkos.secrets` that `chalkctl rotate` names. A material or group without an entry
              rotates generically: each holder gets its materials in every phase, without a pause.
            '';
          };
          maxNodes = mkOption {
            type = types.nullOr types.ints.positive;
            default = null;
            description = "The cluster size expressions' cost estimates assume; 100 when null.";
          };
        };
      }
    );
  };

  config = lib.mkIf (chalkosLib.internal.refuse problems (hooks != { } || cfg != null)) {
    system.build = {
      # The descriptor's JSON, before its check, and the hooks as the check derivation reads them.
      chalkosOrchestrationSource = lib.mkIf (cfg != null) descriptorJSON;
      chalkosHooksSpec = hooksSpec;
      chalkosOrchestration = checked;
    };
    environment.etc = {
      "chalkos/hooks.json".source = "${checked}/hooks.json";
    }
    // lib.optionalAttrs (cfg != null) {
      "chalkos/orchestration.json".source = "${checked}/orchestration.json";
    };
    chalkos.imageDirectory.contractFiles = {
      "hooks.json" = "${checked}/hooks.json";
    }
    // lib.optionalAttrs (cfg != null) {
      "orchestration.json" = "${checked}/orchestration.json";
    };
  };
}
