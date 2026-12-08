# The certificates and trusted keys of the image's services that a node reports in Status beside
# its own: chalkd reads the files when Status asks and reports each by the name it is declared
# under. The image carries /etc/chalkos/status-files.json, which chalkos-rules check reads.
{ config, lib, ... }:
let
  inherit (lib) mkOption types;
  inherit (config.chalkos) certificates trusts;
  json = builtins.toJSON {
    certificates = lib.mapAttrs (_: c: { inherit (c) file optional; }) certificates;
    trusts = lib.mapAttrs (
      _: t:
      { inherit (t) files; } // lib.optionalAttrs (t.issuingLeaf != null) { inherit (t) issuingLeaf; }
    ) trusts;
  };
in
{
  options.chalkos.certificates = mkOption {
    type = types.attrsOf (
      types.submodule {
        options = {
          file = mkOption {
            type = types.str;
            example = "/var/lib/acmedb/pki/server.crt";
            description = "Absolute path of a PEM file whose first certificate is reported.";
          };
          optional = mkOption {
            type = types.bool;
            default = false;
            description = "Leave the certificate out of Status while the file is missing, as before its service first writes it; otherwise Status names the missing file as its problem.";
          };
        };
      }
    );
    default = { };
    description = ''
      Certificates the image's services keep, by the name Status reports each under: its expiry,
      fingerprint and a warning once less than a third of its lifetime remains. The node reports
      its own certificates, the cluster CA and the x509-ca materials and leaves it holds, as
      `material <name>` and `leaf <name>`, without a declaration; those names are reserved.
    '';
  };

  options.chalkos.trusts = mkOption {
    type = types.attrsOf (
      types.submodule {
        options = {
          files = mkOption {
            type = types.nonEmptyListOf types.str;
            description = "Absolute paths of PEM files of certificates and public keys the service trusts.";
          };
          issuingLeaf = mkOption {
            type = types.nullOr types.str;
            default = null;
            description = "Absolute path of a certificate one of them issued, which tells Status the one the service issues with.";
          };
        };
      }
    );
    default = { };
    description = ''
      What the image's services trust, by the name Status reports each under: the fingerprints of
      the certificates and public keys of its files.
    '';
  };

  config = lib.mkIf (certificates != { } || trusts != { }) {
    environment.etc."chalkos/status-files.json".text = json;
    system.build.chalkosStatusFiles = config.environment.etc."chalkos/status-files.json".source;
  };
}
