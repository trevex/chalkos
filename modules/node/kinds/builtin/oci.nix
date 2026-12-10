# The OCI registries chalkd pulls from: their credentials, transport and mirrors.
{ chalkosLib, lib, ... }:
let
  inherit (lib) mkOption types;
  inherit (chalkosLib.internal) builtin dnsName;
  inherit (chalkosLib.internal.api) groups;
  # A host as registries are named: a DNS name, an IPv4 address or an IPv6 address in brackets.
  # The closing bracket stays unescaped: POSIX ERE has no \], and a lone ] is literal in ERE,
  # ECMA-262 and Go alike.
  host = "(${dnsName}|\\[[0-9A-Fa-f:.]+])";
in
{
  chalkos.kinds = {
    Registry = builtin groups.oci // {
      multiple = true;
      description = "The credentials and transport of an OCI registry host, with which chalkd pulls OS images. A flavor that runs containers may hand them to its container runtime too.";
      # chalkd sends a user and a password together, so a Registry gives both or neither.
      rules = [
        {
          description = "A Registry gives username and password together, or neither.";
          rule = "documents.all(n, (documents[n].spec.username == null) == (documents[n].spec.password == null))";
          messageExpression = ''documents.filter(n, (documents[n].spec.username == null) != (documents[n].spec.password == null)).map(n, "Registry " + n).join(", ") + ": give username and password together, or neither to pull anonymously"'';
        }
        {
          description = "A Registry's ca is cluster or PEM certificates.";
          rule = ''documents.all(n, documents[n].spec.ca == null || documents[n].spec.ca == "cluster" || documents[n].spec.ca.contains("-----BEGIN CERTIFICATE-----"))'';
          # The message quotes only a value without a PEM block, which is short.
          messageExpression = ''documents.filter(n, documents[n].spec.ca != null && documents[n].spec.ca != "cluster" && !documents[n].spec.ca.contains("-----BEGIN CERTIFICATE-----")).map(n, "Registry " + n + ": ca is " + documents[n].spec.ca).join(", ") + "; give cluster, or the PEM certificates that verify the host"'';
        }
      ];
      spec = {
        # chalkd authenticates a pull with the Registry of the image's host, so a host has one,
        # whichever way the documents name it: docker.io is index.docker.io, in any case.
        # RegistriesOf checks it again for an upgrade's config, which chalkd reads before the new
        # image's schemas check it.
        host = chalkosLib.mkOption {
          type = types.strMatching "${host}(:[0-9]+)?";
          unique = {
            as = "host";
            hint = "give one Registry per host";
          };
          example = "ghcr.io";
          description = "Host of a registry or of a mirror's endpoint, as image references and endpoints name it, with its port unless it is 443; an IPv6 address in brackets. chalkd pulls OS images from this host with the Registry's credentials, over plain HTTP when insecure is set.";
        };
        username = mkOption {
          type = types.nullOr types.nonEmptyStr;
          default = null;
          description = "User chalkd authenticates to the host as, with the password; null pulls anonymously.";
        };
        password = mkOption {
          type = types.nullOr chalkosLib.types.secretRef;
          default = null;
          description = "Password or token of the user, from a Secret; null pulls anonymously.";
        };
        insecure = mkOption {
          type = types.bool;
          default = false;
          description = "Whether chalkd, chalkctl, chalklab and the chalkos controller reach this host over plain HTTP, with credentials and images unencrypted, and a Mirror may name an http:// endpoint on it. Without it, they read over HTTPS alone, also from private and loopback addresses.";
        };
        ca = mkOption {
          type = types.nullOr types.nonEmptyStr;
          default = null;
          example = "cluster";
          description = "How the reader verifies the host's certificate: null trusts the image's system roots; `cluster` trusts the reader's cluster CAs alone, as a node's chalkd, chalkctl with the cluster's secrets or client file, and the chalkos controller hold them; else PEM certificates, which alone verify the host.";
        };
        clientCertificate = mkOption {
          type = types.nullOr (types.enum [ "cluster" ]);
          default = null;
          example = "cluster";
          description = "Certificate the reader presents when the host asks for one: `cluster` presents the reader's certificate of its own cluster CA, a node's certificate from chalkd, an admin certificate from chalkctl and the chalkos controller; null presents none.";
        };
      };
    };
    Mirror = builtin groups.oci // {
      multiple = true;
      description = "The mirror endpoints that chalkd tries, in order, before a registry itself.";
      spec = {
        # chalkd tries one list of endpoints for a registry, so a registry has one,
        # whichever way the documents name it, as for a Registry's host.
        registry = chalkosLib.mkOption {
          type = types.strMatching "${host}(:[0-9]+)?";
          unique = {
            as = "host";
            hint = "give one Mirror per registry";
          };
          example = "docker.io";
          description = "Host of the registry as image references name it, with its port unless it is 443; an IPv6 address in brackets.";
        };
        endpoints = mkOption {
          type = types.nonEmptyListOf (types.strMatching "https?://${host}(:[0-9]+)?(/[A-Za-z0-9._~%/-]*)?");
          example = [ "https://mirror.example.com" ];
          description = "URLs of the mirror's endpoints, which chalkd, chalkctl and the chalkos controller try in order before the registry itself. A path with a v2 segment is the registry API's root as written, as containerd's override_path takes it: https://host:5000/v2/ghcr.io serves ghcr.io/org/x at /v2/ghcr.io/org/x. Any other path is a prefix, with the API at <path>/v2. Each endpoint uses the Registry of its own host, and an http:// endpoint needs that Registry to set insecure.";
        };
      };
    };
  };
}
