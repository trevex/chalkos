# The images the e2e tests boot, and their secrets. The tests' clusters are the YAML of
# test/fixtures/clusters, whose cluster files name these images' directories.
{ self, pkgs }:
let
  secrets = import ./secrets.nix { inherit pkgs; };
  # Every image has the test image's small partitions and the probe the tests read. test, which
  # the VM tests boot, carries chalklab's Greeting kind, the fixture hook program as the
  # chalktest flavor, whose hooks TestUpgrade calls through chalkd, the flavor's agent, and the
  # loader of TestUpgrade's module from outside the image.
  shared = {
    bootstrapCA = "${secrets}/bootstrap-ca.pem";
    modules = [ ../../modules/testing/test-image.nix ];
  };
  modules = {
    test = [
      ../../modules/testing/agent.nix
      ../../modules/testing/greeting.nix
      ../../modules/testing/hooks.nix
      ../../modules/testing/module-load.nix
    ];
  };
  # The image of modules.<base> on a platform, <base>-<platform>.
  image = base: platform: {
    name = "${base}-${platform}";
    inherit platform;
    modules = modules.${base};
  };
  images = self.lib.mkImages (
    shared
    // {
      images = [
        (image "test" "metal")
        (image "test" "kvm")
      ];
    }
  );
  # An image's metal image again, of the same name, with the module given and a file in /etc and
  # the flavor facts naming the image, so its store, and with it its root hash, differs from the
  # image and from the others.
  imageAs =
    base: name: extra:
    self.lib.mkImage (
      shared
      // {
        name = "${base}-metal";
        platform = "metal";
        modules =
          shared.modules
          ++ modules.${base}
          ++ [
            {
              environment.etc."chalktest-image".text = name;
              chalkos.flavorFacts.image = name;
            }
            extra
          ];
      }
    );
in
images
// {
  inherit secrets;
  # The images e2e-upgrade installs after the test image: the upgrade, which declares a Farewell
  # kind the test image does not, so its config is config the test image refuses, and one that
  # never becomes healthy, as a unit fails at every boot the way a broken service would, and falls
  # back after one try of 30 seconds. The upgrade image's output farewell refuses a Farewell whose
  # message is stay in its check alone, which neither its schema nor chalkctl validate do.
  upgradeImage = imageAs "test" "upgrade" (
    {
      chalkosLib,
      lib,
      pkgs,
      ...
    }:
    {
      chalkos.kinds.Farewell = {
        group = "greeting.example.org";
        version = "v1alpha1";
        spec.message = lib.mkOption {
          type = lib.types.nonEmptyStr;
          description = "What the node says on leaving.";
        };
      };
      chalkos.outputs.farewell = {
        inputs = [ "Farewell" ];
        render = chalkosLib.render.documents [ "Farewell" ];
        # jq -e fails on a Farewell whose message is stay.
        check = chalkosLib.check.each "Farewell/*.json" [
          (lib.getExe pkgs.jq)
          "-e"
          ''.spec.message!="stay"''
          "$FILE"
        ];
      };
    }
  );
  unhealthyImage = imageAs "test" "unhealthy" {
    chalkos.upgrade = {
      bootTries = 1;
      healthTimeout = 30;
    };
    systemd.services.chalktest-broken = {
      description = "Fail, as a broken service does";
      wantedBy = [ "multi-user.target" ];
      serviceConfig = {
        Type = "oneshot";
        ExecStart = "${pkgs.coreutils}/bin/false";
      };
    };
  };
  # The image of the container platform that the container test runs: the motd module, without
  # the test image's shell scripts, so it builds as a release image does.
  containerImage = self.lib.mkImage {
    name = "test-container";
    platform = "container";
    modules = [ ../../modules/testing/motd.nix ];
  };
  # A kernel module for the test image's kernel, from outside the image.
  outsideModule = import ./outside-module.nix {
    inherit pkgs;
    inherit (images.test-metal.nixos.config.boot.kernelPackages) kernel;
  };
}
