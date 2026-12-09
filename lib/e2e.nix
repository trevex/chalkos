# e2eCheck, a check that runs end-to-end tests: a Go test program, which boots images in chalklab
# VMs through pkg/lab/labtest, run in a build with KVM and the variables labtest reads. chalkos's
# own e2e checks are built with it, and so are a flavor's.
{
  defaultNixpkgs,
  overlay,
}:
let
  runTests = import ./run-tests.nix;
in
{
  # A check named name that runs the tests of the program that run matches. program is a Go test
  # program, go test -c's output, as a package with meta.mainProgram. Without it the check builds
  # package as a test program: with goPackage, a flavor's own buildGoModule package, from its
  # source, which must hold package, and its vendored modules, so the flavor keeps one vendorHash;
  # otherwise from the Go module at src with buildGoModule and vendorHash. images names an image
  # directory by the variable it is given in, secrets is the test secrets file, which labtest.Setup
  # links at secrets.json in its copy of the fixtures for a Cluster to name, and fixtures is the
  # directory CHALKLAB_FIXTURES names, which holds the labs and images.json. tools join the
  # build's PATH and vars its environment.
  e2eCheck =
    {
      name,
      run,
      secrets,
      program ? null,
      goPackage ? null,
      src ? null,
      vendorHash ? null,
      package ? "./test/e2e",
      images ? { },
      fixtures ? null,
      tools ? [ ],
      vars ? { },
      timeout ? "60m",
      system ? "x86_64-linux",
      pkgs ? defaultNixpkgs.legacyPackages.${system}.extend overlay,
    }:
    let
      inherit (pkgs) lib;
      # go test -c of package, in place of a Go package's build.
      testProgram = {
        doCheck = false;
        buildPhase = ''
          runHook preBuild
          go test -c -o e2e-tests ${package}
          runHook postBuild
        '';
        installPhase = ''
          runHook preInstall
          install -Dm755 e2e-tests $out/bin/e2e-tests
          runHook postInstall
        '';
        meta.mainProgram = "e2e-tests";
      };
      tests =
        if program != null then
          program
        else if goPackage != null then
          goPackage.overrideAttrs (testProgram // { pname = "${name}-tests"; })
        else
          (pkgs.buildGoModule.override { inherit (pkgs.chalkos) go; }) (
            testProgram
            // {
              pname = "${name}-tests";
              version = "0";
              inherit src vendorHash;
            }
          );
    in
    pkgs.runCommand name
      (
        {
          requiredSystemFeatures = [ "kvm" ];
          # QEMU, headless; the VMs' TPMs; and their network, a switch and the forwards to it.
          nativeBuildInputs = lib.unique (
            [
              pkgs.qemu_test
              pkgs.swtpm
              pkgs.vde2
              pkgs.socat
            ]
            ++ tools
          );
          CHALKLAB_OVMF_CODE = "${pkgs.OVMFFull.fd}/FV/OVMF_CODE.fd";
          CHALKLAB_OVMF_VARS = "${pkgs.OVMFFull.fd}/FV/OVMF_VARS.fd";
          CHALKLAB_CHALKCTL = lib.getExe pkgs.chalkos.chalkctl;
          CHALKLAB_CHALKLAB = lib.getExe pkgs.chalkos.chalklab;
          CHALKLAB_SECRETS = "${secrets}";
        }
        // lib.optionalAttrs (fixtures != null) { CHALKLAB_FIXTURES = "${fixtures}"; }
        // lib.mapAttrs (_: dir: "${dir}") images
        // vars
      )
      ''
        export HOME=$TMPDIR
        # The secrets file is in the read-only store; the run files go to the build's directory.
        export CHALKOSRUNSDIR=$TMPDIR/runs
        ${runTests "${lib.getExe tests} -test.v -test.run '${run}' -test.timeout ${timeout}"}
        touch $out
      '';
}
