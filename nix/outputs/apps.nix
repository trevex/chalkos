{
  pkgs,
  self,
  testing,
  docs,
  ...
}:
let
  inherit (pkgs) lib;
  testEnv = import ../testing/env.nix { inherit pkgs self; };

  # The vendorHash of the Go programs, set again after a change of go.mod or go.sum; see
  # update-vendor-hash.sh. It runs nix of the caller's PATH.
  updateVendorHash = pkgs.writeShellApplication {
    name = "update-vendor-hash";
    runtimeInputs = [
      pkgs.coreutils
      pkgs.gnugrep
      pkgs.gnused
    ];
    text = builtins.readFile ./update-vendor-hash.sh;
  };

  # govulncheck of the Go code, built with the Go release go.mod names, which also types the
  # standard library it checks. It reads the Go vulnerability database at vuln.go.dev and the
  # modules from the module proxy, so it runs on the host rather than as a check, and fails only
  # on a vulnerability that chalkos's code calls. Arguments replace ./..., the packages it checks.
  govulncheck = pkgs.writeShellApplication {
    name = "chalkos-govulncheck";
    runtimeInputs = [
      pkgs.chalkos.go
      pkgs.chalkos.go.tools.govulncheck.latest
    ];
    text = ''
      if [ ! -f go.mod ]; then
        echo "chalkos-govulncheck: run it in the repository's root, where go.mod is" >&2
        exit 1
      fi
      if [ "$#" -eq 0 ]; then
        set -- ./...
      fi
      exec govulncheck "$@"
    '';
  };

  # The container test, which runs the container platform's test image in Docker, out of the Nix
  # sandbox's reach. --privileged runs it privileged and compares the host's core pattern and
  # watchdogs before and after; further arguments go to the test program.
  containerTest = pkgs.writeShellApplication {
    name = "chalkos-container-test";
    text = ''
      if [ "''${1:-}" = --privileged ]; then
        export CHALKOS_CONTAINER_PRIVILEGED=1
        shift
      fi
      export CHALKOS_CONTAINER_IMAGE=${testing.containerImage}
      export CHALKLAB_CHALKCTL=${lib.getExe self.packages.${pkgs.stdenv.hostPlatform.system}.chalkctl}
      export CHALKLAB_SECRETS=${testEnv.e2e.secrets}
      exec ${lib.getExe pkgs.chalkos.chalkos-container-e2e} -test.v -test.timeout 20m "$@"
    '';
  };
in
{
  chalklab = {
    type = "app";
    program = lib.getExe pkgs.chalkos.chalklab;
    meta.description = "Run a chalkos cluster's nodes as QEMU virtual machines on this machine";
  };
  container-test = {
    type = "app";
    program = lib.getExe containerTest;
    meta.description = "Run the container platform's test image in Docker, unprivileged or with --privileged";
  };
  docgen = {
    type = "app";
    program = lib.getExe docs.write;
    meta.description = "Write the documentation pages generated from the code into the working tree";
  };
  docs-serve = {
    type = "app";
    program = lib.getExe docs.serve;
    meta.description = "Serve the documentation from the working tree while it is edited";
  };
  generate = {
    type = "app";
    program = lib.getExe pkgs.chalkos.chalkos-generate;
    meta.description = "Write the deepcopy code of the Kubernetes API types into the working tree";
  };
  govulncheck = {
    type = "app";
    program = lib.getExe govulncheck;
    meta.description = "Check the Go code for known vulnerabilities that it calls";
  };
  update-vendor-hash = {
    type = "app";
    program = lib.getExe updateVendorHash;
    meta.description = "Set the vendorHash of the Go programs after a change of go.mod or go.sum";
  };
}
