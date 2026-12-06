# A descriptor for the fixture hook program's chalktest flavor and an orchestration test of it, a
# reboot, for the image-tests check. No e2e image carries it: their runs stay without one.
{
  chalkosLib,
  config,
  ...
}:
let
  inherit (chalkosLib) cel on;
  inherit (config.chalkos) hooks;
in
{
  chalkos.orchestration = {
    roles.member = cel "true";
    order = [
      {
        select = cel "true";
        maxParallel = 1;
      }
    ];
    phases = {
      beforeReboot.gates = [
        (hooks.echo.on (on.anyOf (cel "node.name != target.name")) {
          args.message = cel "target.name";
        })
      ];
      afterReboot.actions = [ (hooks.settle.on on.target { completion = true; }) ];
    };
  };

  chalkos.tests.fixture-reboot = chalkosLib.orchestrationTest {
    run = "reboot";
    node = "node-1";
    nodes = {
      node-1.config = ./orchestration/node.yaml;
      node-2.config = ./orchestration/node.yaml;
    };
    hooks.settle.node-1 = [
      "RETRY 1s settling"
      "OK settled"
    ];
    expect = ./orchestration/reboot.golden;
  };
}
