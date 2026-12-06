# The fixture hook program in the test images, as a flavor of its own, so TestUpgrade can call a
# hook of a program-only flavor through chalkd and one of its operations through chalkctl, and
# chalkctl status shows the section of its status hooks. Every test image carries it: a fleet
# cluster's images carry one flavor.
{
  chalkosLib,
  config,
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
    check-delivery = chalkosLib.hook { inherit program; };
    # Thin clients of chalktest-agent's socket: its status, and a dial of another node's agent.
    agent-status = chalkosLib.hook {
      inherit program;
      role = "reader";
    };
    agent-dial = chalkosLib.hook {
      inherit program;
      role = "reader";
    };
    material-digest = chalkosLib.hook {
      inherit program;
      role = "reader";
      materials = [ "chalktestToken" ];
    };
    status = chalkosLib.hook {
      inherit program;
      role = "reader";
    };
    status-admin = chalkosLib.hook {
      inherit program;
      role = "admin";
    };
  };
  # Refuses a Greeting whose message is "refuse this delivery", and any delivery while
  # /run/chalktest-busy exists.
  chalkos.nodeHooks.deliveryCheck = config.chalkos.hooks.check-delivery;
  # chalkctl chalktest greet, or ct greet: echo on one node of the cluster, its message the output.
  chalkos.orchestration = {
    # The flavor's section of chalkctl status and its tab on the console.
    status = {
      hook = config.chalkos.hooks.status;
      admin = config.chalkos.hooks.status-admin;
    };
    commands.names = [
      "chalktest"
      "ct"
    ];
    operations.greet = chalkosLib.operation {
      help = "Echo a greeting on a node of the cluster";
      args.text = lib.mkOption {
        type = lib.types.str;
        default = "hello";
        description = "The greeting.";
      };
      steps = [
        (config.chalkos.hooks.echo.on (chalkosLib.on.anyOf (chalkosLib.cel "true")) {
          args.message = chalkosLib.cel "args.text";
          output = {
            name = "greeting";
            type = "text";
          };
        })
      ];
    };
  };
}
