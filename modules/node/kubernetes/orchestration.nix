# The Kubernetes flavor's orchestration: chalkd's built-in Kubernetes hooks and the descriptor the
# engine runs upgrades, reboots and deliveries by. Control planes coordinate and go first, one at a
# time, while their image or the API server their config names changes; a control plane's reboot
# and its API server's restart wait for etcd's quorum on another control plane; a node of the
# cluster is drained before its reboot and uncordoned after it; and a change of the API server is
# planned in stages, the control planes before the other nodes.
{
  chalkosLib,
  config,
  lib,
  ...
}:
let
  inherit (chalkosLib) cel on;
  inherit (config.chalkos) hooks;
  builtin =
    role:
    chalkosLib.hook {
      builtin = true;
      inherit role;
    };
  # The control planes that answer for etcd and the API server: those that are etcd members.
  member = "role.coordinator && node.status.kubernetes.etcd.member";
  anyControlPlane = on.anyOf (cel member);
  anyOtherControlPlane = on.anyOf (cel "${member} && node.name != target.name");
  # Whether the change gives the target another API server than its running config names, patch
  # releases included.
  boundedVersion = ''change.kubernetes.apiServer != "" && target.status.kubernetes.versions.apiServer != change.kubernetes.apiServer'';
  # The cluster's health degraded by the target alone: its etcd member, API server or Node.
  targetOnly = ''
    facts.etcd.voters.filter(v, !v.healthy).all(v, v.name == target.name) &&
    facts.apiServers.filter(a, !a.ready).all(a, a.node == target.name) &&
    facts.nodes.filter(n, !n.ready).all(n, n.name == target.name)'';
  voters = "cluster.nodes.filter(n, n.status.kubernetes.etcd.voter).size()";
  # The specs of the documents of a kind on the nodes that hold one.
  specs =
    kind:
    ''cluster.nodes.filter(n, n.desired.config.documents.exists(d, d.kind == "${kind}")).map(n, n.desired.config.documents.filter(d, d.kind == "${kind}")[0].spec)'';
  sameOnEveryNode = kind: {
    name = "same-${lib.toLower kind}";
    rule = cel "cel.bind(specs, ${specs kind}, specs.all(s, s == specs[0]))";
    message = cel ''"the nodes' ${kind} documents differ; every node of a cluster holds the same ${kind} spec"'';
  };
  oncePerNode = kind: {
    name = "one-${lib.toLower kind}";
    rule = cel ''cluster.nodes.all(n, n.desired.config.documents.filter(d, d.kind == "${kind}").size() <= 1)'';
    message = cel ''"a node holds more than one ${kind} document"'';
  };
in
{
  config = lib.mkIf config.chalkos.kubernetes.enable {
    chalkos.hooks = {
      facts = builtin "reader";
      plan = builtin "reader";
      etcd-quorum = builtin "reader";
      etcd-health = builtin "reader";
      etcd-members = builtin "reader";
      api-servers = builtin "reader";
      node-ready = builtin "reader";
      components-current = builtin "reader";
      drain = builtin "operator";
      uncordon = builtin "operator";
      etcd-leave = builtin "admin";
      etcd-remove-member = builtin "admin";
    };

    chalkos.tests = import ./tests/orchestration.nix { inherit chalkosLib; };

    chalkos.orchestration = {
      inherit (hooks) facts plan;
      roles = {
        coordinator = cel ''node.status.kubernetes.kind == "control-plane"'';
        member = cel ''node.status.kubernetes.phase in ["bootstrapped", "joined"]'';
        vipHolder = cel "node.status.kubernetes.vip.holder";
      };
      holdNote = "cordoned";
      messages.noCoordinator = "%s is drained through a control plane, but the cluster has none to ask; pass --fleet, or give a control plane's address with --address";
      changes.apiServer = cel ''
        desired.config.documents.exists(d, d.kind == "Cluster")
          ? string(imageVersion(desired.config.documents.filter(d, d.kind == "Cluster")[0].spec.images.apiServer))
          : ""'';
      order = [
        {
          select = cel "role.coordinator";
          maxParallel = 1;
          when = cel "change.image || (${boundedVersion})";
        }
        { select = cel "true"; }
      ];
      health = {
        cluster = [
          (hooks.etcd-health.on anyControlPlane { })
          (hooks.api-servers.on anyControlPlane { })
        ];
        expect = cel ''
          facts.etcd.voters.all(v, v.healthy) && facts.etcd.learners.size() == 0 && facts.etcd.leader != "" &&
          facts.apiServers.all(a, a.ready) && facts.nodes.all(n, n.ready)'';
        settle = "1m";
        tolerate.maxUnhealthyNodes = 0;
      };
      phases = {
        beforeReboot = {
          gates = [
            (hooks.etcd-quorum.on anyOtherControlPlane {
              when = cel "role.coordinator";
              args = {
                node = cel "target.name";
                reboot = true;
              };
              disruptive = {
                when = cel "target.status.kubernetes.etcd.voter && ${voters} < 3";
                reason = cel ''"etcd loses its quorum while " + target.name + " reboots, and the cluster's API is down meanwhile"'';
              };
            })
          ];
          actions = [
            (hooks.drain.on anyControlPlane {
              when = cel "role.member";
              args = {
                node = cel "target.name";
                deleteEmptyDir = cel "flags.deleteEmptyDir";
              };
            })
          ];
          timeout = "1m";
          onTimeout = "fail";
          expectDegraded = {
            when = cel targetOnly;
            for = "15m";
          };
        };
        ready.gates = [ (hooks.node-ready.on on.target { when = cel "role.member"; }) ];
        afterReboot.actions = [
          (hooks.uncordon.on anyControlPlane {
            when = cel "role.member";
            completion = true;
            args.node = cel "target.name";
          })
        ];
        beforeDelivery = {
          gates = [
            (hooks.etcd-quorum.on anyOtherControlPlane {
              when = cel "role.coordinator && (${boundedVersion})";
              args = {
                node = cel "target.name";
                reboot = false;
              };
              disruptive = {
                when = cel "target.status.kubernetes.etcd.voter && ${voters} < 3";
                reason = cel ''"the API server of " + target.name + " restarts, and with fewer than three control planes the cluster's API may be unavailable meanwhile"'';
              };
            })
          ];
          timeout = "1m";
          onTimeout = "fail";
        };
        delivered = {
          gates = [ (hooks.components-current.on on.target { }) ];
          expectDegraded = {
            when = cel targetOnly;
            for = "5m";
          };
        };
      };
      flags = {
        deleteEmptyDir = {
          type = "bool";
          default = false;
          help = "evict pods with emptyDir volumes too, deleting their data";
        };
        allowDowngrade = {
          type = "bool";
          default = false;
          help = "deliver an API server one minor older than the newest the control planes run, to undo an upgrade that some control planes have not reached";
        };
      };
      consistency = [
        (sameOnEveryNode "Cluster")
        (sameOnEveryNode "Flannel")
        (sameOnEveryNode "ClusterRegistry")
        (oncePerNode "Cluster")
        (oncePerNode "Flannel")
        (oncePerNode "ClusterRegistry")
      ];
      status.columns = [
        {
          name = "APISERVER";
          value = cel "node.status.kubernetes.versions.apiServer";
        }
        {
          name = "KUBELET";
          value = cel "node.status.kubernetes.versions.kubelet";
        }
      ];
    };
  };
}
