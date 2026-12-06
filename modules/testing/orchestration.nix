# A descriptor for the fixture hook program's chalktest flavor and orchestration tests of it, a
# reboot and a rotation of the material group fixture, for the image-tests check. No e2e image
# carries it: their runs stay without one, and their secrets without the group.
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
      # chalkctl node remove settles on another node about the one it removes; a revocation
      # echoes a retired name on one node.
      remove.actions = [
        (hooks.settle.on (on.anyOf (cel "node.name != target.name")) { })
      ];
      revoke.actions = [
        (hooks.echo.on (on.anyOf (cel "true")) {
          when = cel "entry.retired";
          args.message = cel "entry.name";
        })
      ];
    };
    # The first node by name bootstraps the cluster, whose ID is the name echo answers with; the
    # others join one at a time.
    bootstrap = {
      select = cel "true";
      actions = [ (hooks.echo.on on.target { args.message = cel "'bootstrap'"; }) ];
      clusterId = cel "string(steps.echo.facts.self)";
    };
    join = {
      order = [
        {
          select = cel "true";
          maxParallel = 1;
        }
      ];
      joined = cel "true";
    };
    # Every node takes each phase in turn: settle runs after its delivery, and the node counts
    # once echo answers on it. The finish waits ten minutes after the switch and for echo on one
    # node; the rotation pauses after its refresh with what echo answers on node-2.
    rotations.fixture = {
      hooks = [ hooks.settle ];
      gate = hooks.echo.on on.target { args.message = cel "rotation.phase"; };
      finishAfter = cel "duration('10m')";
      finishGate = hooks.echo.on (on.anyOf (cel "true")) { args.message = cel "'finish'"; };
      pauseAfter = [ "refresh" ];
      notes = hooks.echo.on (on.anyOf (cel "node.name == 'node-2'")) { args.message = cel "'notes'"; };
    };
  };

  chalkos.secrets = {
    materials = {
      fixtureCA = {
        type = "x509-ca";
        subject.commonName = "chalktest fixture";
        group = "fixture";
      };
      fixtureKey = {
        type = "random";
        group = "fixture";
      };
    };
    shares = [
      {
        to = cel "true";
        key = [
          "fixtureCA"
          "fixtureKey"
        ];
      }
    ];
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

  # The same reboot as a simulation of the scenarios of ./orchestration.
  chalkos.tests.fixture-simulation = chalkosLib.simulation { scenarios = ./orchestration; };

  chalkos.tests.fixture-rotate = chalkosLib.orchestrationTest {
    run = "rotate";
    target = "fixture";
    nodes = {
      node-1.config = ./orchestration/node.yaml;
      node-2.config = ./orchestration/node.yaml;
    };
    hooks = {
      settle.node-1 = [
        "RETRY 1s settling"
        "OK settled"
      ];
      echo.node-2 = [ "OK recreate the Secret s1" ];
    };
    expect = ./orchestration/rotate.golden;
  };

  chalkos.tests.fixture-bring-up = chalkosLib.orchestrationTest {
    run = "bring-up";
    nodes = {
      node-1 = {
        config = ./orchestration/node.yaml;
        hookFacts.echo.self = "node-1";
      };
      node-2.config = ./orchestration/node.yaml;
    };
    expect = ./orchestration/bring-up.golden;
  };
}
