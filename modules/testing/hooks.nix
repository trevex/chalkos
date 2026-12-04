# The fixture hook program in the test images, as a flavor of its own, so TestUpgrade can call a
# hook of a program-only flavor through chalkd. Every test image carries it: a fleet cluster's
# images carry one flavor.
{
  chalkosLib,
  lib,
  pkgs,
  ...
}:
let
  program = lib.getExe pkgs.chalkos.chalkos-hook-fixture;
in
{
  chalkos.flavor = "chalktest";
  chalkos.hooks = {
    echo = chalkosLib.hook {
      inherit program;
      role = "reader";
    };
    settle = chalkosLib.hook { inherit program; };
    refuse = chalkosLib.hook {
      inherit program;
      role = "reader";
    };
    token = chalkosLib.hook {
      inherit program;
      role = "reader";
    };
    # Without the hardened sandbox, so what peek sees is chalkd's floor for hook units alone.
    peek = chalkosLib.hook {
      inherit program;
      role = "reader";
      sandbox = chalkosLib.sandbox.noExec;
    };
  };
}
