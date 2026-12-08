# The chalktest flavor's service, as a flavor out of tree runs one on a stock chalkd: chalktest-agent
# of test/fixtures/agent, granted the node's certificate, which it serves node peers with on port
# 50100, and the withheld Manifest documents, whose embedded objects it alone reads. chalkd reloads
# it on a new Greeting, the boot's health check waits for it, and Status reports its own
# certificate. Its output chalktest-facts holds the image's flavor facts and the Greetings'
# messages. The flavor's material chalktestToken goes to every node, which the hook
# material-digest reads; the node issuer goes, with its key, to c1 alone, through whose chalkd the
# other nodes renew their certificates, at the Endpoint issuer.
{
  chalkosLib,
  config,
  lib,
  pkgs,
  ...
}:
let
  agent = "chalktest-agent.service";
  facts = "${config.chalkos.outputs.chalktest-facts.dir}/facts.json";
in
{
  chalkos.flavorFacts.image = lib.mkDefault "test";

  chalkos.secrets = {
    materials.chalktestToken = {
      type = "random";
      bytes = 32;
    };
    shares = [
      {
        to = chalkosLib.cel "true";
        key = [ "chalktestToken" ];
      }
      {
        to = chalkosLib.cel "node.name == 'c1'";
        key = [ "nodeIssuer" ];
      }
    ];
    grantTo.${agent} = [ "node" ];
  };
  chalkos.nodeCertificate.renewVia.endpoint = chalkosLib.cel "'issuer'";

  chalkos.kinds.Manifest = {
    group = "chalktest.example.org";
    version = "v1alpha1";
    withheld = true;
    spec.object = lib.mkOption {
      type = chalkosLib.types.embeddedObject;
      description = "An object the agent reads as it is.";
    };
  };

  chalkos.outputs.chalktest-facts = {
    inputs = [ "Greeting" ];
    render = [
      (pkgs.writeShellScript "chalktest-facts" ''
        exec ${lib.getExe pkgs.jq} -c --slurpfile image "$1" \
          '{image: $image[0].image, greetings: [.documents.Greeting // [] | .[].spec.message]}' > "$OUT/facts.json"
      '')
      config.environment.etc."chalkos/flavor-facts.json".source
    ];
  };
  chalkos.effects.chalktest-agent = chalkosLib.reloadOn { kinds = [ "Greeting" ]; } [ agent ];
  chalkos.upgrade.healthUnits = [ agent ];
  chalkos.certificates.agent.file = "/var/lib/chalktest/agent.crt";

  networking.firewall.allowedTCPPorts = [ 50100 ];
  systemd.services.chalktest-agent = {
    description = "The chalktest flavor's agent";
    wantedBy = [ "multi-user.target" ];
    # The Manifests, as credentials.
    chalkos.kinds = [ "Manifest" ];
    # It talks TCP to other nodes' agents, on an unprivileged port.
    serviceConfig = chalkosLib.sandbox.hardened // {
      RestrictAddressFamilies = [
        "AF_UNIX"
        "AF_INET"
        "AF_INET6"
      ];
      Type = "notify";
      ExecStart = "${lib.getExe pkgs.chalkos.chalktest-agent} --facts ${facts}";
      ExecReload = "${pkgs.coreutils}/bin/kill -HUP $MAINPID";
      RuntimeDirectory = "chalktest";
      StateDirectory = "chalktest";
      Restart = "on-failure";
    };
  };
}
