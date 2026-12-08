# How the image's nodes renew their node certificates. A node that holds its cluster's node
# issuer, with its key, signs its own renewal; any other node asks the chalkd at the Endpoint
# renewVia names, which must hold the node issuer. Without either, chalkctl node renew renews it.
# The image carries /etc/chalkos/node-certificate.json, which chalkos-rules check compiles.
{
  config,
  lib,
  ...
}:
let
  inherit (lib) mkOption types;
  cfg = config.chalkos.nodeCertificate;
  celType = types.addCheck types.attrs (v: v ? __cel) // {
    name = "cel";
    description = ''CEL expression, as chalkosLib.cel "…" gives it'';
  };
  json = builtins.toJSON {
    renewVia = {
      endpoint = cfg.renewVia.endpoint.__cel;
      inherit (cfg.renewVia) port;
    };
  };
in
{
  options.chalkos.nodeCertificate.renewVia = mkOption {
    type = types.nullOr (
      types.submodule {
        options = {
          endpoint = mkOption {
            type = celType;
            example = lib.literalExpression ''chalkosLib.cel "config[\"acme.example/v1\"].Cluster[\"main\"].spec.endpoint.name"'';
            description = ''
              CEL over `config`, the config the node runs, and `node`, as an effect's `when` reads
              them, that gives the name of an `Endpoint` document. The node renews its certificate
              through chalkd at the Endpoint's addresses, in order, never its host name.
            '';
          };
          port = mkOption {
            type = types.str;
            default = "chalkd";
            description = "The name of the Endpoint's port chalkd serves at; chalkd's port 50000 when the Endpoint has no port of the name.";
          };
        };
      }
    );
    default = null;
    description = ''
      Where a node of the image that holds no node issuer renews its node certificate: chalkd at
      an Endpoint, which signs it with the node issuer it holds, through
      `NodeService.IssueNodeCertificate`. A node that holds its cluster's node issuer, with its
      key, as `chalkos.secrets.shares` gives it to some nodes, signs its own renewal. Null leaves the
      renewal to `chalkctl node renew` on the nodes that hold no node issuer.
    '';
  };

  config = lib.mkIf (cfg.renewVia != null) {
    environment.etc."chalkos/node-certificate.json".text = json;
    system.build.chalkosNodeCertificate = config.environment.etc."chalkos/node-certificate.json".source;
  };
}
