# Tests: config files a node could be given and what the image should make of them, the files its
# outputs render, the refusals it gives and the effects a change takes, and orchestration tests,
# whose run of the engine against a fake cluster must say what a golden file says.
# `chalkos-rules test` runs config tests with the checks chalkd runs, chalkos-orchestration-test
# orchestration tests; nix flake check runs them through a flake's checks, from
# chalkos.lib.testsOf, and the image's build only with chalkos.testsOnBuild.
{
  chalkosLib,
  config,
  lib,
  pkgs,
  ...
}:
let
  inherit (chalkosLib.internal) refuse;
  cfg = config.chalkos.tests;
  # Facts by name, each any JSON value, as a fact's file or command gives it.
  factValues = lib.types.attrsOf (pkgs.formats.json { }).type;

  refusal = {
    options = {
      kind = lib.mkOption {
        type = lib.types.str;
        default = "";
        example = "Peer";
        description = "Kind of the refused document; empty for a refusal of no one document.";
      };
      name = lib.mkOption {
        type = lib.types.str;
        default = "";
        example = "uplink";
        description = "Name of the refused document; empty for a refusal of no one document.";
      };
      path = lib.mkOption {
        type = lib.types.str;
        default = "";
        example = "spec.interfaces[2]";
        description = "Path of the refused field in the document; empty for the whole document.";
      };
      message = lib.mkOption {
        type = lib.types.str;
        example = "enp3s0 has no Network document";
        description = "The refusal's message, exactly as chalkctl prints it.";
      };
    };
  };

  json = (pkgs.formats.json { }).type;

  orchestrationNode = {
    options = {
      config = lib.mkOption {
        type = lib.types.path;
        example = lib.literalExpression "./tests/db-1.yaml";
        description = "YAML or JSON file of the node's desired documents.";
      };
      running = lib.mkOption {
        type = lib.types.nullOr lib.types.path;
        default = null;
        description = "YAML or JSON file of the documents the node runs; `config` when null.";
      };
      status = lib.mkOption {
        type = lib.types.attrsOf (lib.types.attrsOf json);
        default = { };
        example = {
          acmedb = {
            member = true;
            leader = true;
          };
        };
        description = "The node's `node.status`: the facts its flavor's facts hook answers, by flavor.";
      };
      hookFacts = lib.mkOption {
        type = lib.types.attrsOf (lib.types.attrsOf json);
        default = { };
        description = "Facts a hook answers with on the node in place of its status, by hook, such as a plan hook's stages.";
      };
      image = lib.mkOption {
        type = lib.types.attrsOf json;
        default = { };
        description = "The flavor facts of the image the node runs, which the descriptor reads as `node.image`, with the field names of the facts' protojson.";
      };
    };
  };

  # A simulation test: chalksim runs the scenarios of a directory against the image's bundle.
  simulation = {
    options = {
      scenarios = lib.mkOption {
        type = lib.types.path;
        example = lib.literalExpression "./sim/scenarios";
        description = ''
          Directory of the scenarios, every YAML or JSON file of kind Scenario under it, with the
          files they name by relative paths, such as their nodes' documents and golden files.
          `chalksim run` simulates each fixed scenario and `chalksim explore` each exploration.
        '';
      };
      model = lib.mkOption {
        type = lib.types.nullOr lib.types.path;
        default = null;
        example = lib.literalExpression "./sim/model.yaml";
        description = "The flavor's model file, which replaces the model the scenarios name.";
      };
      goldens = lib.mkOption {
        type = lib.types.nullOr lib.types.path;
        default = null;
        example = lib.literalExpression "./sim/golden";
        description = "Directory the scenarios' golden files are relative to; their own directory without it.";
      };
      explore.seeds = lib.mkOption {
        type = lib.types.str;
        default = "1-64";
        description = "The seeds the test runs each exploration scenario with.";
      };
    };
  };

  orchestration = {
    options = {
      run = lib.mkOption {
        type = lib.types.enum [
          "upgrade"
          "reboot"
          "deliver"
          "rotate"
          "bring-up"
        ];
        description = ''
          The run: an upgrade of every node to `image`, a reboot of `node`, a delivery of every
          node's `config`, a rotation of `target` on a cluster lab whose materials are generated
          from `chalkos.secrets`, going past every pause, or a bring-up of that cluster from
          nothing through the descriptor's `bootstrap` and `join`.
        '';
      };
      target = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "fixture";
        description = "The material or group of `chalkos.secrets` a rotation rotates.";
      };
      nodes = lib.mkOption {
        type = lib.types.attrsOf (lib.types.submodule orchestrationNode);
        description = "The cluster's nodes by name, each running this image.";
      };
      expect = lib.mkOption {
        type = lib.types.path;
        example = lib.literalExpression "./tests/upgrade.golden";
        description = ''
          Golden file of the run's trail: the waves it planned, each line the run says and
          `run <state>`. The lines of the nodes of a wave that change at once are grouped by node.
          A rotation's trail is each line the rotation says, its pauses with their notes, the
          finish's waits and how it ended.
        '';
      };
      node = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        description = "The node a reboot reboots.";
      };
      image = {
        name = lib.mkOption {
          type = lib.types.str;
          default = "${config.chalkos.image.name}-next";
          defaultText = lib.literalExpression ''"''${config.chalkos.image.name}-next"'';
          description = "The name of the image an upgrade gives every node, which carries this image's descriptor and hooks.";
        };
        facts = lib.mkOption {
          type = lib.types.attrsOf json;
          default = { };
          description = "The flavor facts of the image an upgrade gives, which the descriptor reads as `node.image` once a node runs it, with the field names of the facts' protojson.";
        };
      };
      hooks = lib.mkOption {
        type = lib.types.attrsOf (lib.types.attrsOf (lib.types.listOf lib.types.str));
        default = { };
        example = {
          leader-transfer.db-2 = [
            "RETRY 5s"
            "OK"
          ];
        };
        description = ''
          Hooks' answers by hook and node, in order, the last one repeating: `OK [message]`,
          `RETRY [delay [message]]`, `DENIED REASON [message]`, `FAILED [message]` or `HANG`,
          which never answers. A hook without answers answers OK, with the node's facts when it
          gives facts.
        '';
      };
      health = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        default = [ ];
        example = [
          "OK"
          "DENIED LAGGING db-3 is behind"
          "OK"
        ];
        description = "Answers of the descriptor's cluster health hooks, one per look, in the form of `hooks`, unless `hooks` scripts the hook on a node. Each node takes the list from its first entry.";
      };
      set = lib.mkOption {
        type = lib.types.attrsOf (
          lib.types.attrsOf (
            lib.types.oneOf [
              lib.types.bool
              lib.types.int
              lib.types.str
            ]
          )
        );
        default = { };
        example = {
          acmedb.maxLag = 5;
        };
        description = "Values of the descriptor's flags by flavor and flag, as `--set` gives them.";
      };
      allowDisruption = lib.mkOption {
        type = lib.types.bool;
        default = false;
        description = "Whether the run has `--allow-disruption`.";
      };
      allowDegraded = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        description = "The reason of `--allow-degraded`; null without it.";
      };
      maxUnavailable = lib.mkOption {
        type = lib.types.ints.positive;
        default = 1;
        description = "The run's `--max-unavailable`.";
      };
    };
  };

  test = {
    options = {
      config = lib.mkOption {
        type = lib.types.nullOr lib.types.path;
        default = null;
        example = lib.literalExpression "./tests/two-peers.yaml";
        description = ''
          YAML or JSON file of a node's documents, as a delivery gives them: a file of the flake,
          such as `./tests/two-peers.yaml`, or of the store. The test checks them as a set, as
          chalkd checks a delivery, without the documents of the node's identity, such as its
          SystemDisk, which a test need not hold. A test has `config` or `orchestration`.
        '';
      };
      orchestration = lib.mkOption {
        type = lib.types.nullOr (lib.types.submodule orchestration);
        default = null;
        example = lib.literalExpression ''
          chalkosLib.orchestrationTest {
            run = "upgrade";
            nodes.db-1 = { config = ./tests/db.yaml; status.acmedb.member = true; };
            expect = ./tests/upgrade.golden;
          }
        '';
        description = ''
          An orchestration test, as `chalkosLib.orchestrationTest` gives it: the engine runs `run`
          against a fake cluster of `nodes`, which run this image, with the hooks' answers
          scripted, in virtual time, and its trail must equal the file `expect`. It needs
          `chalkos.orchestration`.
        '';
      };
      simulation = lib.mkOption {
        type = lib.types.nullOr (lib.types.submodule simulation);
        default = null;
        example = lib.literalExpression ''
          chalkosLib.simulation {
            scenarios = ./sim/scenarios;
            model = ./sim/model.yaml;
          }
        '';
        description = ''
          A simulation test, as `chalkosLib.simulation` gives it: chalksim runs the image's
          descriptor and hook table, `system.build.chalkosOrchestration`, through each scenario of
          `scenarios` in virtual time, checks its expectations, golden files and invariants, and
          explores each exploration over `explore.seeds`. It needs `chalkos.orchestration`.
          `system.build.chalksim` is chalksim with this bundle preset.
        '';
      };
      before = lib.mkOption {
        type = lib.types.nullOr lib.types.path;
        default = null;
        example = lib.literalExpression "./tests/one-peer.yaml";
        description = ''
          YAML or JSON file of the node's documents before `config`, which makes the test one of
          a change from these documents to those of `config`: change rules compare the two, and
          the effects due are those of the change. It must be accepted, or the test fails. Null
          makes the test one of a first delivery.
        '';
      };
      node = lib.mkOption {
        type = lib.types.str;
        default = "example";
        description = "Name of the node, which rules read as `node.name` and renderers and validators as `.node.name`. Rules read the node's static addresses as `node.addresses`, from the test's `config`.";
      };
      facts = lib.mkOption {
        type = factValues;
        default = { };
        example = {
          greetingLock.message = "hello";
        };
        description = ''
          Facts that rules and effects' `when` conditions read as `facts.<name>`, by name, each
          any JSON value. A fact the test leaves out reads as null. Each must be a fact of
          `chalkos.facts`.
        '';
      };
      oldFacts = lib.mkOption {
        type = factValues;
        default = { };
        example = {
          greetingLock = null;
        };
        description = ''
          Facts as they were before the change, in the form of `facts`, which the check of
          `before` and effects' `when` conditions read.
        '';
      };
      outputs = lib.mkOption {
        type = lib.types.attrsOf lib.types.path;
        default = { };
        example = lib.literalExpression "{ bird-conf = ./tests/two-peers/bird-conf; }";
        description = ''
          Golden files of outputs of `chalkos.outputs`, by output: a directory that holds
          exactly the files the output renders from `config`, with the hash of each store path
          written as `eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee`. A missing, extra or different file fails
          the test. An output left out is rendered and checked, but its files are not compared. An
          output that renders no files has no golden directory in a flake of a git repository,
          as git keeps no empty directory, so a test leaves it out.
        '';
      };
      refusals = lib.mkOption {
        type = lib.types.listOf (lib.types.submodule refusal);
        default = [ ];
        example = [
          {
            kind = "Peer";
            name = "uplink";
            path = "spec.interfaces[2]";
            message = "enp3s0 has no Network document; bird binds the session to an interface the node configures";
          }
        ];
        description = ''
          The refusals the config gets, from the kinds' schemas, change rules, validators and
          outputs' checks, in the order chalkctl prints them, each once. They are always
          compared: the default, an empty list, expects the config to be accepted.
        '';
      };
      effects = lib.mkOption {
        type = lib.types.nullOr (lib.types.listOf lib.types.str);
        default = null;
        example = [ "bird" ];
        description = ''
          Names of the effects of `chalkos.effects` the change from `before` to `config` takes,
          sorted by name. An empty list expects none. Null leaves
          the effects unchecked. A test that sets it needs `before`.
        '';
      };
    };
  };

  # The files of the runner's output that no test's directory may be.
  reservedNames = [
    "summary.txt"
    "failures"
    "goldens.tsv"
  ];
  # What is wrong with a test: its name names its directory of the results, and what it names
  # must be the image's.
  testProblems =
    name: t:
    let
      where = "chalkos.tests.${name}";
      undeclared =
        field: given:
        map (f: "${where}.${field}.${f}: the image declares no fact ${f}") (
          lib.filter (f: !(config.chalkos.facts ? ${f})) (lib.attrNames given)
        );
    in
    lib.optional
      (
        lib.elem name [
          ""
          "."
          ".."
        ]
        || lib.hasInfix "/" name
        || lib.elem name reservedNames
        || builtins.match ".*[[:cntrl:]].*" name != null
      )
      "${where}: a test's name is a file name, without control characters, and none of ${lib.concatStringsSep ", " reservedNames}"
    ++ lib.optional (
      lib.length (
        lib.filter (x: x != null) [
          t.config
          t.orchestration
          t.simulation
        ]
      ) != 1
    ) "${where}: give it config, orchestration or simulation, one of them"
    ++ lib.optional (
      t.orchestration != null && config.chalkos.orchestration == null
    ) "${where}: an orchestration test needs chalkos.orchestration"
    ++ lib.optional (
      t.simulation != null && config.chalkos.orchestration == null
    ) "${where}: a simulation test needs chalkos.orchestration"
    ++ lib.optional (
      t.orchestration != null
      && t.orchestration.run == "reboot"
      && !(t.orchestration.nodes ? ${toString t.orchestration.node})
    ) "${where}.orchestration.node: a reboot needs the node it reboots, one of nodes"
    ++
      lib.optional
        (t.orchestration != null && (t.orchestration.run == "rotate") != (t.orchestration.target != null))
        "${where}.orchestration.target: a rotation, and only a rotation, names the material or group it rotates"
    ++ lib.optional (
      t.effects != null && t.before == null
    ) "${where}.effects: effects are those of a change, so the test needs before"
    ++ map (o: "${where}.outputs.${o}: the image has no output ${o}") (
      lib.filter (o: !(config.chalkos.outputs ? ${o})) (lib.attrNames t.outputs)
    )
    ++ map (e: "${where}.effects: the image has no effect ${e}") (
      lib.filter (e: !(config.chalkos.effects ? ${e})) (lib.defaultTo [ ] t.effects)
    )
    ++ undeclared "facts" t.facts
    ++ undeclared "oldFacts" t.oldFacts;

  problems = lib.concatLists (lib.mapAttrsToList testProblems cfg);
  configTests = lib.filterAttrs (_: t: t.config != null) cfg;
  orchestrationTests = lib.filterAttrs (_: t: t.orchestration != null) cfg;
  simulationTests = lib.filterAttrs (_: t: t.simulation != null) cfg;

  # The config tests as chalkos-rules test reads them.
  testsJSON = pkgs.writeText "chalkos-tests.json" (
    refuse problems (
      builtins.toJSON {
        tests = lib.mapAttrs (_: t: {
          inherit (t)
            effects
            facts
            node
            oldFacts
            refusals
            ;
          config = "${t.config}";
          before = if t.before == null then null else "${t.before}";
          outputs = lib.mapAttrs (_: p: "${p}") t.outputs;
        }) configTests;
      }
    )
  );

  # What an orchestration test got, which never fails for a test that does: the run's trail, the
  # test binary's output and, when the trail differs from the golden file, a file failed.
  orchestrationResult =
    name: o:
    let
      script = pkgs.writeText "chalkos-orchestration-script.json" (
        builtins.toJSON {
          inherit (o)
            run
            target
            node
            hooks
            health
            set
            allowDisruption
            maxUnavailable
            ;
          image = if o.run == "upgrade" then o.image else null;
          allowDegraded = lib.defaultTo "" o.allowDegraded;
          nodes = lib.mapAttrs (_: n: {
            inherit (n) status hookFacts image;
            config = builtins.readFile n.config;
            running = if n.running == null then "" else builtins.readFile n.running;
          }) o.nodes;
        }
      );
      bundle = config.system.build.chalkosOrchestration;
      # The image's declarations of materials, which a rotation's secrets are generated from.
      secrets = config.environment.etc."chalkos/secrets.json".source;
    in
    pkgs.runCommand "chalkos-orchestration-result-${lib.strings.sanitizeDerivationName name}"
      { nativeBuildInputs = [ pkgs.chalkos.chalkos-orchestration-test ]; }
      ''
        mkdir test $out
        ln -s ${bundle}/orchestration.json ${bundle}/hooks.json test/
        ln -s ${secrets} test/secrets.json
        cp ${script} test/script.json
        cp ${o.expect} test/expect.golden
        chalkos-orchestration-test test $out/trail > $out/log 2>&1 || touch $out/failed
      '';
  orchestrationResults = lib.mapAttrs (name: t: orchestrationResult name t.orchestration) (
    refuse problems orchestrationTests
  );
  # What a simulation test got, which never fails for a test that does: chalksim's output, and a
  # file failed when a scenario failed.
  simulationResult =
    name: s:
    pkgs.runCommand "chalksim-result-${lib.strings.sanitizeDerivationName name}"
      { nativeBuildInputs = [ chalksim ]; }
      ''
        mkdir $out
        cd $out
        chalksim run ${flags s} ${s.scenarios} > $out/log 2>&1 || touch $out/failed
        chalksim explore ${flags s} --seeds ${lib.escapeShellArg s.explore.seeds} ${s.scenarios} >> $out/log 2>&1 || touch $out/failed
      '';
  simulationResults = lib.mapAttrs (name: t: simulationResult name t.simulation) (
    refuse problems simulationTests
  );
  # chalksim's flags of a simulation test, beside the bundle system.build.chalksim presets.
  flags =
    s:
    lib.concatStringsSep " " (
      lib.optional (s.model != null) "--model ${s.model}"
      ++ lib.optional (s.goldens != null) "--goldens ${s.goldens}"
    );
  # chalksim with the image's bundle preset.
  chalksim = pkgs.writeShellScriptBin "chalksim" ''
    cmd=''${1:-}
    [ $# -gt 0 ] && shift
    exec ${pkgs.chalkos.chalksim}/bin/chalksim "$cmd" --bundle ${config.system.build.chalkosOrchestration} "$@"
  '';
  # What each test got, which never fails for a test that does.
  results =
    pkgs.runCommand "chalkos-test-results" { nativeBuildInputs = [ pkgs.chalkos.chalkos-rules ]; }
      ''
        chalkos-rules test ${config.system.build.chalkosRulesImage} ${testsJSON} $out
      '';
  # The tests' summary, built only when every test passes; otherwise the build fails with the
  # FAIL and WARN lines and a diff of each output's golden files and the files it rendered.
  tests = pkgs.runCommand "chalkos-tests" { nativeBuildInputs = [ pkgs.diffutils ]; } ''
    if [ -s ${results}/failures ]; then
      grep -v '^PASS ' ${results}/summary.txt >&2
      while IFS=$'\t' read -r test output golden got; do
        echo >&2
        echo "test $test, output $output: the golden files differ from what it rendered:" >&2
        diff -ruN "$golden" "${results}/$got" >&2 || true
        echo "to take what it rendered, with DIR the directory of chalkos.tests.$test.outputs.$output:" >&2
        echo "  rm -r DIR && cp -r --no-preserve=mode ${results}/$got DIR && git add DIR" >&2
      done < ${results}/goldens.tsv
      exit 1
    fi
    # A warning fails no test, but the build shows it.
    grep '^WARN ' ${results}/summary.txt >&2 || true
    cat ${results}/summary.txt > $out
    failed=
    ${lib.concatStrings (
      lib.mapAttrsToList (name: r: ''
        if [ -e ${r}/failed ]; then
          echo ${lib.escapeShellArg "orchestration test ${name} failed:"} >&2
          cat ${r}/log >&2
          if [ -e ${r}/trail ]; then
            echo ${lib.escapeShellArg "to take its trail, with FILE the file of chalkos.tests.${name}.orchestration.expect:"} >&2
            echo "  cp ${r}/trail FILE" >&2
          fi
          failed=1
        else
          echo ${lib.escapeShellArg "PASS ${name}"} >> $out
        fi
      '') orchestrationResults
    )}
    ${lib.concatStrings (
      lib.mapAttrsToList (name: r: ''
        if [ -e ${r}/failed ]; then
          echo ${lib.escapeShellArg "simulation test ${name} failed:"} >&2
          cat ${r}/log >&2
          echo ${lib.escapeShellArg "a shrunk failure is under ${r}/testdata/failures; to rerun outside Nix: nix run <image>.config.system.build.chalksim -- run FILE"} >&2
          failed=1
        else
          echo ${lib.escapeShellArg "PASS ${name}"} >> $out
        fi
      '') simulationResults
    )}
    [ -z "$failed" ]
  '';
in
{
  options.chalkos.tests = lib.mkOption {
    type = lib.types.attrsOf (lib.types.submodule test);
    default = { };
    example = lib.literalExpression ''
      {
        # A second Peer: bird.conf gets its session, and bird reloads.
        two-peers = {
          before = ./tests/one-peer.yaml;
          config = ./tests/two-peers.yaml;
          outputs.bird-conf = ./tests/two-peers/bird-conf;
          effects = [ "bird" ];
        };
      }
    '';
    description = ''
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
    '';
  };

  options.chalkos.testsOnBuild = lib.mkOption {
    type = lib.types.bool;
    default = false;
    description = ''
      Whether the image directory's build runs the tests of `chalkos.tests` and fails when one
      does. The tests change neither the image's content nor its root hash; without this,
      `nix flake check` runs them through `chalkos.lib.testsOf`.
    '';
  };

  config = {
    system.build = {
      chalkosTestsJSON = testsJSON;
      chalkosTestResults = results;
      chalkosTests = tests;
      chalksim = lib.mkIf (config.chalkos.orchestration != null) chalksim;
    };
    chalkos.imageDirectory.checks = lib.mkIf config.chalkos.testsOnBuild [ tests ];
  };
}
