# The node's host name and the secrets other documents reference.
{ chalkosLib, lib, ... }:
let
  inherit (lib) mkOption types;
  inherit (chalkosLib.internal) builtin dnsName;
  inherit (chalkosLib.internal.api) groups;
in
{
  chalkos.kinds = {
    Host = builtin groups.core // {
      description = "The host name the node sets at boot.";
      spec.hostname = mkOption {
        type = types.nullOr (types.strMatching dnsName);
        default = null;
        description = "Host name set at boot; null takes the node's name in the fleet documents.";
      };
    };
    Secret = builtin groups.core // {
      multiple = true;
      description = "Secret values that other documents name by reference, such as a Registry's password.";
      spec.data = mkOption {
        type = types.attrsOf types.str;
        description = "Secret values by key, which secretRef fields of other documents name.";
      };
    };
  };
}
