# Tests: config files a node could be given and what the image should make of them, the files its
# outputs render, the refusals it gives and the effects a change takes, and simulation tests,
# whose scenarios run the engine against simulated clusters and check what they expect.
# `chalkos-rules test` runs config tests with the checks chalkd runs, chalksim simulation tests;
# nix flake check runs them through a flake's checks, from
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
          SystemDisk, which a test need not hold. A test has `config` or `simulation`.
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
      (t.config == null) == (t.simulation == null)
    ) "${where}: give it config or simulation, one of them"
    ++ lib.optional (
      t.simulation != null && config.chalkos.orchestration == null
    ) "${where}: a simulation test needs chalkos.orchestration"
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
  # The bundle under test: the image's descriptor and hook table, and its declarations of
  # materials, secrets.json, which a rotation's secrets are generated from.
  bundle = pkgs.linkFarm "chalksim-bundle" {
    "orchestration.json" = "${config.system.build.chalkosOrchestration}/orchestration.json";
    "hooks.json" = "${config.system.build.chalkosOrchestration}/hooks.json";
    "secrets.json" = config.environment.etc."chalkos/secrets.json".source;
  };
  # chalksim with the image's bundle preset.
  chalksim = pkgs.writeShellScriptBin "chalksim" ''
    cmd=''${1:-}
    [ $# -gt 0 ] && shift
    exec ${pkgs.chalkos.chalksim}/bin/chalksim "$cmd" --bundle ${bundle} "$@"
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
      `<test>/effects.json`, and builds whatever the tests got. A simulation test, from
      `chalkosLib.simulation`, runs chalksim over the image's descriptor and hook table.
      `system.build.chalkosTests` fails when a test does, with a diff of each output's golden
      files or chalksim's output; it lists a `PASS` line per test. An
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
