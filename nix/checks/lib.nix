# What the flake checks share: the test images and their environment, and the builders of the
# checks that run a node's units, validate a directory of YAML or report evaluation tests.
{
  pkgs,
  self,
  testing,
}:
let
  inherit (pkgs) lib;
  chalkPkgs = self.packages.${pkgs.stdenv.hostPlatform.system};
  # The test image, whose units the unit checks run.
  worker = testing.test-kvm.nixos;

  # Runs the script as root of user and network namespaces of its own. In there:
  # - run/ and var/ of the build directory are /run and /var;
  # - /etc holds the worker's schemas and the root user alone, nothing of the host's.
  # The units' scripts so run as on a node, and their chalkcfg reads the documents the script
  # writes below /run/chalkos/config.
  onNode = script: ''
    mkdir -p run/chalkos/config var etc/chalkos
    echo 'root:x:0:0:root:/:/bin/sh' >etc/passwd
    echo 'root:x:0:' >etc/group
    printf '127.0.0.1 localhost\n::1 localhost\n' >etc/hosts
    ln -s ${worker.config.environment.etc."chalkos/schemas".source} etc/chalkos/schemas
    bwrap --unshare-user --uid 0 --gid 0 --unshare-net --cap-add ALL \
      --ro-bind /nix /nix --ro-bind /bin /bin --dev /dev --bind /proc /proc --tmpfs /tmp \
      --ro-bind "$PWD/etc" /etc --bind "$PWD/run" /run --bind "$PWD/var" /var \
      --bind "$PWD" "$PWD" --chdir "$PWD" ${lib.getExe script}
  '';

  # The functions of a check's script:
  # - fail <message>: reports the error, runs the script's debug function, if it defines one, to
  #   print what explains the failure, and fails the check;
  # - retry <tries> <message> <command>...: runs the command until it succeeds, at most tries
  #   times, 0.1 seconds apart, and fails with the message if it never does; with an empty message
  #   it returns 1 instead, and the caller must test the result;
  # - refuses <what> <pattern> <command>...: the command, what names it, must fail, and what it
  #   prints, which stays in refused.log, must hold the pattern as fixed text; an empty pattern
  #   checks nothing of what it prints.
  prelude = ''
    fail() {
      echo "error: $*" >&2
      if declare -F debug >/dev/null; then debug; fi
      exit 1
    }
    retry() {
      local tries=$1 message=$2 try
      shift 2
      for ((try = 1; try <= tries; try++)); do
        if "$@"; then return 0; fi
        if ((try < tries)); then sleep 0.1; fi
      done
      if [ -n "$message" ]; then fail "$message"; fi
      return 1
    }
    refuses() {
      local what=$1 pattern=$2
      shift 2
      if "$@" >refused.log 2>&1; then fail "$what accepted it"; fi
      [ -z "$pattern" ] || grep -qF -- "$pattern" refused.log || fail "$what refused it without $pattern: $(cat refused.log)"
    }
  '';
in
{
  inherit
    chalkPkgs
    prelude
    worker
    ;
  testEnv = import ../testing/env.nix { inherit pkgs self; };

  # Tests skip when a tool or variable is missing, so a check must not pass on skipped or zero tests.
  runTests = command: ''
    set -o pipefail
    ${command} 2>&1 | tee "$TMPDIR/test.log"
    if grep -q -- '--- SKIP' "$TMPDIR/test.log"; then
      echo "error: a test was skipped" >&2
      exit 1
    fi
    if ! grep -q -- '--- PASS' "$TMPDIR/test.log"; then
      echo "error: no test ran" >&2
      exit 1
    fi
  '';

  # A check that runs the test script as on a node, with the tools given on its PATH. The script
  # is shellchecked, and runs with errexit, nounset and pipefail. It may call the functions of
  # prelude and:
  # - document <group> <Kind> <name> <spec>: writes the v1alpha1 config document of the JSON spec
  #   where chalkd delivers it;
  # - stub <name>: a sh script stub/<name> that runs what the standard input holds.
  unitCheck =
    name: runtimeInputs: text:
    pkgs.runCommand "chalkos-${name}" { nativeBuildInputs = [ pkgs.bubblewrap ]; } ''
      ${onNode (
        pkgs.writeShellApplication {
          name = "chalkos-${name}-test";
          inherit runtimeInputs;
          text =
            prelude
            + ''
              document() {
                local dir=/run/chalkos/config/$1/$2
                mkdir -p "$dir"
                printf '{"apiVersion":"%s/v1alpha1","kind":"%s","metadata":{"name":"%s"},"spec":%s}\n' \
                  "$1" "$2" "$3" "$4" >"$dir/$3.json"
              }
              stub() {
                mkdir -p stub
                {
                  echo '#!/bin/sh'
                  cat
                } >"stub/$1"
                chmod +x "stub/$1"
              }
            ''
            + text;
        }
      )}
      touch $out
    '';

  # A check that copies the directory, links the image directories given below it by their
  # relative paths, and runs the command in it; the command is chalkctl validate unless given.
  validateDirectory =
    {
      name,
      src,
      images,
      command ? "chalkctl validate",
    }:
    pkgs.runCommand "chalkos-${name}" { nativeBuildInputs = [ pkgs.chalkos.chalkctl ]; } ''
      cp -r ${src} tree
      chmod -R u+w tree
      ${lib.concatStrings (
        lib.mapAttrsToList (link: image: ''
          mkdir -p "$(dirname tree/${link})"
          ln -s ${image} tree/${link}
        '') images
      )}
      cd tree
      ${command}
      touch $out
    '';

  # A check of tests in the form of lib.runTests: each test* attribute has an expr and an expected
  # value. It builds when every test passes and fails its build, not the evaluation, with the tests
  # that failed, so the other checks of the same nix build still build. A test whose comparison
  # throws fails too; builtins.tryEval catches throw and assert alone, so another error, such as a
  # missing attribute, still fails the evaluation.
  evalTests =
    name: description: tests:
    let
      shown =
        value:
        let
          r = builtins.tryEval (lib.generators.toPretty { } value);
        in
        if r.success then r.value else "<throws>";
      failed = lib.concatLists (
        lib.mapAttrsToList (
          test: t:
          let
            r = builtins.tryEval (t.expr == t.expected);
          in
          lib.optional (lib.hasPrefix "test" test && !(r.success && r.value)) (
            if r.success then
              "${test}:\n  expected: ${shown t.expected}\n  result: ${shown t.expr}"
            else
              "${test}: the expression throws"
          )
        ) tests
      );
    in
    pkgs.runCommand "chalkos-${name}-tests"
      {
        # Values are shown, never built.
        report = builtins.unsafeDiscardStringContext (
          lib.optionalString (
            failed != [ ]
          ) "${description} tests failed:\n${lib.concatStringsSep "\n" failed}\n"
        );
        passAsFile = [ "report" ];
      }
      ''
        if [ -s "$reportPath" ]; then
          cat "$reportPath" >&2
          exit 1
        fi
        touch $out
      '';
}
