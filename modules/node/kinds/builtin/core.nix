# The node's host name, the secrets and the endpoints other documents reference.
{ chalkosLib, lib, ... }:
let
  inherit (lib) mkOption types;
  inherit (chalkosLib.internal) builtin dnsName;
  inherit (chalkosLib.internal.api) groups;
  inherit (chalkosLib.types) address;
  # A lower-case DNS label, and a lower-case DNS name of such labels joined by dots, which URLs
  # and certificates take as written.
  label = "[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?";
  lowerDNSName = "${label}([.]${label})*";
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
    Endpoint = builtin groups.core // {
      multiple = true;
      description = "A named address with ports in front of some of a cluster's nodes, through which clients and the cluster's own nodes reach it. Every node of a cluster holds the same Endpoint documents; fields reference one with endpointRef.";
      rules = [
        {
          description = "An Endpoint's host is a DNS name, not an address.";
          # The pattern of host lets dotted digits through, and an IPv6 address has colons,
          # which it refuses already.
          rule = ''documents.all(n, documents[n].spec.host == null || !documents[n].spec.host.matches("^[0-9.]+$"))'';
          messageExpression = ''documents.filter(n, documents[n].spec.host != null && documents[n].spec.host.matches("^[0-9.]+$")).map(n, "Endpoint " + n + ": host " + documents[n].spec.host + " is an address; list it in spec.addresses").join("; ")'';
        }
      ];
      spec = {
        host = chalkosLib.mkOption {
          type = types.nullOr (types.strMatching lowerDNSName);
          default = null;
          fixed = "cluster";
          description = "DNS name of the endpoint, in lower case. URLs, kubeconfigs and the API server certificate name it; health checks and the VIP keep using the addresses.";
        };
        addresses = chalkosLib.mkOption {
          type = types.nonEmptyListOf address;
          fixed = "cluster";
          description = "The endpoint's addresses, at most one per family for a Kubernetes API server's.";
        };
        ports = chalkosLib.mkOption {
          type = types.listOf (
            types.submodule {
              options = {
                name = mkOption {
                  type = types.strMatching label;
                  description = "Name of the port, which an endpointRef names.";
                };
                port = mkOption {
                  type = types.ints.between 1 65535;
                  description = "TCP port number, from 1 to 65535.";
                };
              };
            }
          );
          default = [ ];
          fixed = "cluster";
          unique = {
            by = [ "name" ];
            hint = "give each port its own name";
          };
          description = "The endpoint's ports by name.";
        };
      };
    };
  };
}
