{
  pkgs,
  self,
  testing,
  docs,
  sbom,
  ...
}:
let
  # chalkctl and chalkbuild as the flake's packages, whose version commands name the git revision
  # they were built from. Only these two take it: a revision in a program of the images, or in the
  # chalkbuild their oci attributes run, would rebuild every image on every commit. Their sbom is
  # the CycloneDX SBOM a release publishes beside the binary.
  withRevision =
    program:
    program.overrideAttrs (
      final: old: {
        ldflags = old.ldflags ++ [
          "-X github.com/chalkos-dev/chalkos/pkg/version.Revision=${self.rev or self.dirtyRev or "unknown"}"
        ];
        passthru = old.passthru // {
          sbom = sbom.program final.finalPackage;
        };
      }
    );
in
{
  inherit (pkgs.chalkos)
    chalkcfg
    chalkd
    chalklab
    chalklab-e2e
    chalkos-console
    chalkos-hook-fixture
    chalkos-module-policy
    chalkos-storage
    chalksim
    chalktest-agent
    ;
  chalkbuild = withRevision pkgs.chalkos.chalkbuild;
  chalkctl = withRevision pkgs.chalkos.chalkctl;

  test-secureboot = import ../testing/secureboot.nix { inherit pkgs; };
  test-secrets = testing.secrets;

  # The documentation site.
  docs = docs.site;

  test-image = testing.test-metal;
  # The test image on KVM, which chalklab runs for the core cluster test.
  test-kvm-image = testing.test-kvm;
  # The test image of the container platform, which the app container-test runs.
  test-container-image = testing.containerImage;
  # The test image's OCI image layout, as mkImage's oci writes it.
  test-image-oci = testing.test-metal.oci;
  # The repart definitions of the test image's system region, which it ships.
  test-repart-definitions = testing.test-metal.nixos.config.environment.etc."chalkos/repart.d".source;
  test-installer = testing.installer;
  test-upgrade-image = testing.upgradeImage;
  test-unhealthy-image = testing.unhealthyImage;
  # The module from outside the image that TestUpgrade's module policy step hands to a node.
  test-outside-module = testing.outsideModule;

  # The installer without a Bootstrap CA: it accepts any client until it installs a node.
  installer = self.lib.mkInstaller { };
}
