# The orchestration tests of the Kubernetes descriptor: the engine runs it against fake clusters of
# three control planes and a worker, or of one control plane, with the hooks' answers as chalkd's
# built-in hooks give them, and each trail must equal its golden file.
{ chalkosLib }:
let
  clusterID = "8f3a1c62d0e94b17";
  controlPlanes = [
    "cp1"
    "cp2"
    "cp3"
  ];
  # The facts hook's answer of a node: a bootstrapped control plane, cp1 leading etcd and holding
  # the VIP, or a joined worker, on the API server and kubelet given.
  facts =
    {
      name,
      api ? "1.37.2",
      kubelet ? "1.37.2",
    }:
    let
      cp = builtins.substring 0 2 name == "cp";
    in
    {
      kubernetes = {
        kind = if cp then "control-plane" else "worker";
        phase = if cp then "bootstrapped" else "joined";
        nodeReady = "True";
        versions = {
          apiServer = api;
          controllerManager = if cp then api else "";
          scheduler = if cp then api else "";
          inherit kubelet;
        };
        addonsApplied = cp;
        etcd = {
          member = cp;
          voter = cp;
          learner = false;
          leader = name == "cp1";
          healthy = cp;
          clusterId = if cp then clusterID else "";
        };
        vip.holder = name == "cp1";
        controlPlaneCurrent = cp;
      };
    };
  # The health hooks' answers of a healthy cluster of the control planes and nodes named, and the
  # plan hook's of the stages given.
  hookFacts = cps: nodes: stages: {
    etcd-health.etcd = {
      voters = map (n: {
        name = n;
        healthy = true;
      }) cps;
      learners = [ ];
      leader = "cp1";
      clusterId = clusterID;
    };
    api-servers = {
      apiServers = map (n: {
        node = n;
        ready = true;
        version = "1.37.2";
      }) cps;
      nodes = map (n: {
        name = n;
        ready = true;
      }) nodes;
    };
    plan.stages = stages;
  };
  # A cluster of the control planes and workers named, each with its desired config file and, when
  # it runs another one, its running file, and the stages the plan answers.
  cluster =
    {
      cps ? controlPlanes,
      workers ? [ "w1" ],
      config ? (
        name:
        if builtins.substring 0 2 name == "cp" then ./orchestration/cp.yaml else ./orchestration/worker.yaml
      ),
      running ? (_: null),
      stages ? [ ],
      api ? "1.37.2",
      # The API server the nodes' config names once the run changed them; api when null.
      after ? null,
    }:
    builtins.listToAttrs (
      map (name: {
        inherit name;
        value = {
          config = config name;
          running = running name;
          status = facts { inherit name api; };
          statusAfter =
            if after == null then
              null
            else
              facts {
                inherit name;
                api = after;
              };
          hookFacts = hookFacts cps (cps ++ workers) stages;
        };
      }) (cps ++ workers)
    );
  byKind =
    cp: worker: name:
    if builtins.substring 0 2 name == "cp" then cp else worker;
  # The stages the plan hook gives a change of the API server, as orchestration.Plan makes them.
  atNewAPIServer = ''cluster.nodes.filter(n, n.role.coordinator && n.status.kubernetes.phase == "bootstrapped").all(n, n.status.kubernetes.versions.apiServer == stage.versions.apiServer)'';
  stagesTo =
    {
      version,
      image,
      ahead ? false,
    }:
    [
      {
        name = "control-plane";
        select = "role.coordinator";
        config = "desired";
        image = if ahead then "running" else image;
        done = atNewAPIServer;
        versions.apiServer = version;
      }
      {
        name = if ahead then "kubelets" else "nodes";
        select = if ahead then "true" else "!role.coordinator";
        config = "desired";
        inherit image;
        requires = atNewAPIServer;
        versions.apiServer = version;
      }
    ];
in
{
  # An upgrade that leaves the API server: the control planes one at a time, each held for etcd's
  # quorum on another and drained, then the worker; a settle before and after each.
  kubernetes-upgrade-order = chalkosLib.orchestrationTest {
    run = "upgrade";
    image.name = "k8s-2";
    nodes = cluster { };
    expect = ./orchestration/upgrade-order.golden;
  };

  # A delivery of a new API server patch: the control planes first, one at a time, each held for
  # etcd's quorum and on trial until its components run it, then the worker.
  kubernetes-bounded-delivery = chalkosLib.orchestrationTest {
    run = "deliver";
    nodes = cluster {
      config = byKind ./orchestration/cp-1.37.3.yaml ./orchestration/worker-1.37.3.yaml;
      running = byKind ./orchestration/cp.yaml ./orchestration/worker.yaml;
      after = "1.37.3";
      stages = stagesTo {
        version = "1.37.3";
        image = "running";
      };
    };
    expect = ./orchestration/bounded-delivery.golden;
  };

  # A delivery that leaves the API server, a Flannel change: every node in batches.
  kubernetes-unbounded-delivery = chalkosLib.orchestrationTest {
    run = "deliver";
    maxUnavailable = 2;
    nodes = cluster {
      config = byKind ./orchestration/cp-mtu.yaml ./orchestration/worker-mtu.yaml;
      running = byKind ./orchestration/cp.yaml ./orchestration/worker.yaml;
    };
    expect = ./orchestration/unbounded-delivery.golden;
  };

  # A minor upgrade whose kubelets would be newer than the API servers: the control planes' config
  # on the images they run, then every node's image.
  kubernetes-minor-upgrade = chalkosLib.orchestrationTest {
    run = "upgrade";
    image.name = "k8s-1.38";
    nodes = cluster {
      config = byKind ./orchestration/cp-1.38.1.yaml ./orchestration/worker-1.38.1.yaml;
      running = byKind ./orchestration/cp.yaml ./orchestration/worker.yaml;
      after = "1.38.1";
      stages = stagesTo {
        version = "1.38.1";
        image = "desired";
        ahead = true;
      };
    };
    expect = ./orchestration/minor-upgrade.golden;
  };

  # An upgrade of the image with a new API server patch: the control planes with both, then the
  # worker.
  kubernetes-patch-upgrade = chalkosLib.orchestrationTest {
    run = "upgrade";
    image.name = "k8s-2";
    nodes = cluster {
      config = byKind ./orchestration/cp-1.37.3.yaml ./orchestration/worker-1.37.3.yaml;
      running = byKind ./orchestration/cp.yaml ./orchestration/worker.yaml;
      after = "1.37.3";
      stages = stagesTo {
        version = "1.37.3";
        image = "desired";
      };
    };
    expect = ./orchestration/patch-upgrade.golden;
  };

  # A minor downgrade the plan hook refuses: nothing changes.
  kubernetes-refused-downgrade = chalkosLib.orchestrationTest {
    run = "upgrade";
    image.name = "k8s-1.36";
    nodes = cluster { };
    hooks.plan.cp1 = [
      "DENIED kubernetes.chalkos.dev/DOWNGRADE_UNSUPPORTED images.apiServer: v1.36.7 is older than the API server 1.37 that cp1 runs, a minor downgrade, which etcd and the API server's storage versions do not support; pass --set kubernetes.allowDowngrade=true only to undo an upgrade that some control planes have not reached"
    ];
    expect = ./orchestration/refused-downgrade.golden;
  };

  # A cluster of one control plane loses its API while it reboots: refused without
  # --allow-disruption, and with it the reboot goes ahead, saying why.
  kubernetes-single-control-plane = chalkosLib.orchestrationTest {
    run = "reboot";
    node = "cp1";
    nodes = cluster {
      cps = [ "cp1" ];
      workers = [ ];
    };
    expect = ./orchestration/single-control-plane.golden;
  };
  kubernetes-single-control-plane-allowed = chalkosLib.orchestrationTest {
    run = "reboot";
    node = "cp1";
    allowDisruption = true;
    nodes = cluster {
      cps = [ "cp1" ];
      workers = [ ];
    };
    expect = ./orchestration/single-control-plane-allowed.golden;
  };

  # cp3's etcd member turns unhealthy while cp1 upgrades: the run pauses at the next safe point
  # and resumes once the cluster settled.
  kubernetes-pause = chalkosLib.orchestrationTest {
    run = "upgrade";
    image.name = "k8s-2";
    nodes = cluster { };
    health = (builtins.genList (_: "OK") 12) ++ [
      "DENIED kubernetes.chalkos.dev/ETCD_MEMBER_UNHEALTHY cp3: etcd unhealthy (context deadline exceeded)"
      "OK"
    ];
    expect = ./orchestration/pause.golden;
  };
}
