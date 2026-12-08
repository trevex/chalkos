# Checks of the repository's code, documentation, workflows and examples.
{
  pkgs,
  self,
  checkLib,
  docs,
  ...
}:
let
  inherit (pkgs) lib;
  inherit (checkLib) testEnv;
  # Every file of the repository, by its path relative to the root.
  repoFiles =
    let
      walk =
        dir: path:
        lib.concatLists (
          lib.mapAttrsToList (
            name: type:
            let
              sub = if path == "" then name else "${path}/${name}";
            in
            if type == "directory" then walk (dir + "/${name}") sub else [ sub ]
          ) (builtins.readDir dir)
        );
    in
    walk ../.. "";
  # The image directories the e2e fixtures' cluster files name, by their paths below
  # test/fixtures/clusters. images.json there names, for each path, the variable that names the
  # image in the e2e tests, which read it too.
  fixtureImages = lib.mapAttrs (_: variable: testEnv.imageDirs.${variable}) (
    lib.importJSON ../../test/fixtures/clusters/images.json
  );
  # A check that builds the Go code of the whole tree, its tests included, in its buildPhase.
  goCheck =
    args:
    pkgs.chalkos.buildGoProgram (
      {
        paths = pkgs.chalkos.treeGoPaths;
        withTests = true;
        installPhase = "touch $out";
      }
      // args
    );
in
{
  go-unit = goCheck (
    {
      pname = "chalkos-go-unit";
      nativeBuildInputs = testEnv.tools;
      # With the VM checks running alongside, a package's tests can take longer than go test's
      # default of 10 minutes.
      buildPhase = ''
        runHook preBuild
        ${checkLib.runTests "go test -v -timeout 30m ./pkg/... ./cmd/..."}
        runHook postBuild
      '';
    }
    // testEnv.vars
  );

  # The Go code, the e2e tests included, is gofmt-formatted and passes go vet and staticcheck,
  # with the checks staticcheck.conf selects; pkg/imagecheck also with the tag vmtest of its VM
  # test. Each program built from source paths of its own lists the directories of the packages it
  # imports: every one lies below a path, and every path holds one.
  go-lint = goCheck {
    pname = "chalkos-go-lint";
    nativeBuildInputs = [
      pkgs.chalkos.go.tools.staticcheck.latest
      pkgs.jq
    ];
    goPrograms = builtins.toJSON (
      map
        (
          name:
          let
            program = pkgs.chalkos.${name};
          in
          {
            inherit name;
            inherit (program) subPackages;
            test = program.goTest or false;
            paths = map (lib.removePrefix "./") program.goPaths;
          }
        )
        [
          "chalkbuild"
          "chalkcfg"
          "chalkd"
          "chalkos-console"
          "chalkos-hook-fixture"
          "chalkos-networkd-schema"
          "chalkos-render"
          "chalkos-rules"
          "chalkos-storage"
          "chalksim"
          "chalktest-agent"
        ]
    );
    buildPhase = ''
      runHook preBuild
      cp ${../../staticcheck.conf} staticcheck.conf
      unformatted=$(gofmt -l pkg cmd test)
      if [ -n "$unformatted" ]; then
        echo "error: gofmt would change these files:" >&2
        echo "$unformatted" >&2
        exit 1
      fi
      go vet ./pkg/... ./cmd/... ./test/...
      go vet -tags vmtest ./pkg/imagecheck
      XDG_CACHE_HOME=$TMPDIR/cache staticcheck ./pkg/... ./cmd/... ./test/...
      XDG_CACHE_HOME=$TMPDIR/cache staticcheck -tags vmtest ./pkg/imagecheck

      failed=
      for name in $(jq -r '.[].name' <<<"$goPrograms"); do
        program=$(jq -c --arg name "$name" '.[] | select(.name == $name)' <<<"$goPrograms")
        listed=$(jq -r '.paths[]' <<<"$program")
        # A test binary imports its package's test dependencies too.
        test=$(jq -r 'if .test then "-test" else "" end' <<<"$program")
        imported=$(go list -deps $test -f '{{.Dir}}' $(jq -r '.subPackages[] | "./" + .' <<<"$program") \
          | sed -n "s|^$PWD/||p" | sort -u)
        for dir in $imported; do
          covered=
          for path in $listed; do
            case "$dir/" in "$path"/*) covered=1 ;; esac
          done
          if [ -z "$covered" ]; then
            echo "error: $name imports ./$dir, which nix/packages/$name.nix does not list" >&2
            failed=1
          fi
        done
        for path in $listed; do
          used=
          for dir in $imported; do
            case "$dir/" in "$path"/*) used=1 ;; esac
          done
          if [ -z "$used" ]; then
            echo "error: nix/packages/$name.nix lists ./$path, of which $name imports no package" >&2
            failed=1
          fi
        done
      done
      [ -z "$failed" ]
      runHook postBuild
    '';
  };

  # The generated API code is committed; it must match what buf generates from the proto files.
  api-generated =
    pkgs.runCommand "chalkos-api-generated"
      {
        nativeBuildInputs = [
          pkgs.buf
          pkgs.protoc-gen-go
          pkgs.chalkos.protoc-gen-connect-go
          pkgs.protoc-gen-doc
        ];
        src = pkgs.lib.fileset.toSource {
          root = ../../.;
          fileset = pkgs.lib.fileset.unions [
            ../../buf.yaml
            ../../buf.gen.yaml
            ../../api
            ../../pkg/api
          ];
        };
      }
      ''
        export HOME=$TMPDIR
        cp -r $src work
        chmod -R u+w work
        cd work
        buf lint
        rm -r pkg/api
        buf generate
        diff -ru $src/pkg/api pkg/api
        touch $out
      '';

  # The generated deepcopy code of the Kubernetes API types is committed; it must match what
  # controller-gen makes from the types.
  deepcopy-generated = goCheck {
    pname = "chalkos-deepcopy-generated";
    nativeBuildInputs = [ pkgs.chalkos.chalkos-generate ];
    buildPhase = ''
      runHook preBuild
      chalkos-generate
      if ! diff -ru "$src/pkg/fleet/v1alpha1" pkg/fleet/v1alpha1; then
        echo "error: the generated deepcopy code is stale; run nix run .#generate and commit the result" >&2
        exit 1
      fi
      runHook postBuild
    '';
  };

  # The quick start's flake, as the page shows it, with this flake as its chalkos and no bootstrap
  # CA in place of the bootstrap-ca.pem the reader writes: its image and its dev shell evaluate,
  # and the image carries no flavor.
  quick-start =
    let
      system = pkgs.stdenv.hostPlatform.system;
      page = builtins.readFile ../../docs/get-started/quick-start.md;
      blocks = builtins.split "```nix title=\"flake.nix\"\n" page;
      snippet = lib.head (lib.splitString "\n```" (lib.elemAt blocks 2));
      flake = import (
        builtins.toFile "flake.nix" (lib.replaceStrings [ "./bootstrap-ca.pem" ] [ "null" ] snippet)
      );
      outputs = flake.outputs {
        chalkos = self;
        self = { };
      };
      image = outputs.packages.${system}.node-kvm;
    in
    assert lib.assertMsg (
      lib.length blocks == 3
    ) "docs/get-started/quick-start.md shows no flake.nix, or more than one";
    assert lib.isString image.drvPath;
    assert lib.isString outputs.devShells.${system}.default.drvPath;
    assert lib.assertMsg (
      image.nixos.config.chalkos.flavor == null
    ) "the quick start's image carries a flavor";
    pkgs.runCommand "chalkos-quick-start" { } "touch $out";

  # The extensions example: its flake builds a metal image with the Rack and Hardware extensions,
  # and chalkctl validate accepts its node's YAML, Rack and Hardware documents
  # included, with that image where its Image points.
  example-extensions =
    let
      example = (import ../../examples/extensions/flake.nix).outputs {
        chalkos = self;
        self = { };
      };
    in
    checkLib.validateDirectory {
      name = "example-extensions";
      src = ../../examples/extensions;
      images."images/node-metal" = example.packages.${pkgs.stdenv.hostPlatform.system}.node-metal;
    };

  # The GitHub workflows pass actionlint, with shellcheck for their scripts, which reads the inputs
  # of the repository's own actions. So do the workflow and the script of the guide that releases
  # a cluster's own images, which the page includes. The scripts of .github/scripts pass
  # shellcheck, and their test passes.
  workflows =
    pkgs.runCommand "chalkos-workflows"
      {
        nativeBuildInputs = [
          pkgs.actionlint
          pkgs.gitMinimal
          pkgs.jq
          pkgs.shellcheck
        ];
        src = lib.fileset.toSource {
          root = ../../.;
          fileset = lib.fileset.unions [
            ../../.github/workflows
            ../../.github/actions
            ../../.github/scripts
            ../../docs/guides/release-your-images/release-images.yml
            ../../docs/guides/release-your-images/release-images.sh
          ];
        };
      }
      ''
        cd $src
        actionlint -shellcheck shellcheck .github/workflows/*.yml docs/guides/release-your-images/release-images.yml
        shellcheck docs/guides/release-your-images/release-images.sh .github/scripts/*.sh
        bash .github/scripts/test.sh
        touch $out
      '';

  # Renovate's configuration and that of the guide that releases a cluster's own images pass its
  # validator.
  renovate =
    pkgs.runCommand "chalkos-renovate"
      {
        nativeBuildInputs = [ pkgs.renovate ];
        src = lib.fileset.toSource {
          root = ../../.;
          fileset = lib.fileset.unions [
            ../../.github/renovate.json5
            ../../docs/guides/release-your-images/renovate.json5
          ];
        };
      }
      ''
        cd $src
        HOME=$(mktemp -d) renovate-config-validator --strict
        HOME=$(mktemp -d) renovate-config-validator --strict --no-global docs/guides/release-your-images/renovate.json5
        touch $out
      '';

  # security-insights.yml is valid against the CUE schema of the OpenSSF Security Insights version
  # it names, which a new version of the specification brings here with its hash.
  security-insights =
    let
      version = "2.2.0";
      schema = pkgs.fetchurl {
        url = "https://raw.githubusercontent.com/ossf/security-insights-spec/v${version}/spec/schema.cue";
        sha256 = "1caqrla6q94g31wj0347i9y2lwg0zdzsga7jd64zr12l1d3n2jsf";
      };
    in
    pkgs.runCommand "chalkos-security-insights"
      {
        nativeBuildInputs = [
          pkgs.cue
          pkgs.yq-go
        ];
        insights = ../../security-insights.yml;
      }
      ''
        named=$(yq '.header.schema-version' "$insights")
        if [ "$named" != ${version} ]; then
          echo "error: security-insights.yml names the schema version $named, and the check has ${version}" >&2
          exit 1
        fi
        cp ${schema} schema.cue
        cp "$insights" security-insights.yml
        cue vet -c -d '#SecurityInsights' schema.cue security-insights.yml
        touch $out
      '';

  # The Nix files are formatted as nix fmt formats them, hold no unused binding or argument
  # (deadnix) and pass statix, except for the lints statix.toml leaves out.
  nix-lint =
    pkgs.runCommand "chalkos-nix-lint"
      {
        nativeBuildInputs = [
          pkgs.nixfmt
          pkgs.deadnix
          pkgs.statix
          pkgs.gnugrep
        ];
        src = lib.fileset.toSource {
          root = ../..;
          fileset = lib.fileset.unions [
            (lib.fileset.fileFilter (
              f:
              lib.any f.hasExt [
                "nix"
                "go"
                "proto"
                "md"
                "toml"
                "tmpl"
                "json"
                "golden"
                "yaml"
                "yml"
              ]
            ) ../..)
            ../../statix.toml
            ./layer-word-allow.txt
          ];
        };
      }
      ''
        cd $src
        nixfmt --check $(find . -name '*.nix' | sort)
        deadnix --fail .
        statix check --config statix.toml .
        # The word layer names OCI layers alone since flavors replaced layers. grep exits 1 when
        # it matches no line and 2 on an error, which fails the check. Comments and empty lines
        # leave the allowlist first, as an empty pattern would match every line.
        grep -v -E '^[[:space:]]*(#|$)' nix/checks/layer-word-allow.txt > "$TMPDIR/allow"
        rc=0
        grep -r -n -i -w -E 'layers?' . > "$TMPDIR/hits" || rc=$?
        [ "$rc" -le 1 ] || exit "$rc"
        rc=0
        left=$(sed 's#^\./##' "$TMPDIR/hits" | grep -v -E -f "$TMPDIR/allow") || rc=$?
        [ "$rc" -le 1 ] || exit "$rc"
        if [ -n "$left" ]; then
          echo "layer names a flavor here; say flavor, or add the OCI use to nix/checks/layer-word-allow.txt:" >&2
          echo "$left" >&2
          exit 1
        fi
        # Each cluster has its own CA: the code below pkg/ names no OS CA. Tests may, to check that
        # older files are refused, and so may the refusal of the rotation target os-ca, which names
        # what replaced it.
        rc=0
        osca=$(grep -r -n -E 'OS CA|osCA|os-ca' --include='*.go' --exclude='*_test.go' pkg \
          | grep -v '^pkg/clustersecrets/target\.go:') || rc=$?
        [ "$rc" -le 1 ] || exit "$rc"
        if [ -n "$osca" ]; then
          echo "error: the code names the OS CA, which each cluster's own CA replaced; say cluster CA:" >&2
          echo "$osca" >&2
          exit 1
        fi
        # Every package below pkg/ or cmd/ is importable from outside this module, as
        # docs/contribute/conventions.md#layout says; none lives in a directory named internal.
        internal=$(find pkg cmd -type d -name internal)
        if [ -n "$internal" ]; then
          echo "error: no directory below pkg/ or cmd/ may be named internal; packages are public:" >&2
          echo "$internal" >&2
          exit 1
        fi
        touch $out
      '';

  # No path of the repository holds a character golang.org/x/mod/zip refuses when it builds this
  # module's zip for `go get`. golang.org/x/mod/module.CheckFilePath allows a letter, a digit, a
  # space, the path separator / and !#$%&()+,-.=@[]^_{}~, plus any other Unicode letter; this
  # check allows the same ASCII set and refuses every other ASCII character and, since a Nix
  # regex cannot ask whether a rune is a Unicode letter, every non-ASCII byte too. Two testdata
  # fixtures of cmd/chalkos-storage need a systemd-escaped name, which holds a backslash; they
  # keep that name out of their own path, in cmd/chalkos-storage/testdata/generate/escaped, which
  # cmd/chalkos-storage/generate_test.go maps back to the name runGenerate writes.
  module-paths =
    let
      bad = lib.filter (p: builtins.match ".*[^][!#$%&()+,.=@^_{}~ /A-Za-z0-9-].*" p != null) repoFiles;
    in
    pkgs.runCommand "chalkos-module-paths" { bad = lib.concatLines bad; } ''
      if [ -n "$bad" ]; then
        echo "error: these paths hold a character golang.org/x/mod/zip refuses when it builds this module's zip for \`go get\`:" >&2
        printf '%s' "$bad" >&2
        exit 1
      fi
      touch $out
    '';

  # The documentation site builds strictly and shows only commands that exist.
  docs = docs.check;
  # The pages generated from the code are those in the repository.
  docs-generated = docs.generated;

  # Every node of the e2e fixtures has config its image accepts, as chalkctl validate checks it
  # against the directory of its image in the cluster files.
  fixtures = checkLib.validateDirectory {
    name = "fixtures";
    src = ../../test/fixtures/clusters;
    images = fixtureImages;
    # Every Cluster of every file of cluster files, one at a time, as chalkctl validates one
    # cluster; the clusters' other files at the top, such as lab files, hold none. The fixtures
    # write each Cluster's metadata on the line after its kind.
    command = ''
      files=$(grep -l '^kind: Cluster$' */*.yaml)
      test -n "$files"
      for docs in $files; do
        clusters=$(sed -n '/^kind: Cluster$/{n;s/^metadata: {name: \([^,}]*\).*/\1/p}' "$docs")
        test -n "$clusters"
        for c in $clusters; do
          chalkctl validate --file "$docs" --cluster "$c"
        done
      done
    '';
  };
}
