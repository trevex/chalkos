# The managed secrets a flavor declares: materials chalkctl generates per cluster and keeps in the
# secrets file, leaves it issues from them for each node, what each role of the cluster receives,
# and the units that read them as credentials. They are built into /etc/chalkos/secrets.json, which
# the image's directory and the contract of its OCI artifact carry, so chalkctl reads them without
# a node. chalkd keeps a node's materials on STATE and copies those of grantTo to
# /run/chalkos/materials/<unit>, which each granted unit loads as its credentials.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  inherit (lib) mkOption types;
  cfg = config.chalkos.secrets;
  celType = types.addCheck types.attrs (v: v ? __cel) // {
    name = "chalkosCel";
    description = ''CEL expression, as chalkosLib.cel "…" writes one'';
  };
  materialName = types.strMatching "[a-z][a-zA-Z0-9]*";
  lifetime = types.strMatching "[0-9]+[ydhm]";
  subject = types.submodule {
    options = {
      commonName = mkOption {
        type = types.nonEmptyStr;
        description = "Common name of the CA.";
      };
      organizations = mkOption {
        type = types.listOf types.nonEmptyStr;
        default = [ ];
        description = "Organizations of the CA's subject.";
      };
    };
  };
  material = types.submodule {
    options = {
      type = mkOption {
        type = types.enum [
          "x509-ca"
          "signing-key"
          "named-symmetric-key"
          "random"
        ];
        description = "Type of the material. The set is closed.";
      };
      subject = mkOption {
        type = types.nullOr subject;
        default = null;
        description = "Subject of an x509-ca.";
      };
      algorithm = mkOption {
        type = types.enum [
          "ecdsa-p256"
          "ed25519"
          "rsa-3072"
        ];
        default = "ecdsa-p256";
        description = "Key algorithm of an x509-ca (ecdsa-p256 only) or a signing-key.";
      };
      lifetime = mkOption {
        type = lifetime;
        default = "10y";
        description = "Lifetime of an x509-ca, such as 10y or 90d.";
      };
      crossSign = mkOption {
        type = types.bool;
        default = false;
        description = "Whether a rotation of the x509-ca cross-signs the new CA with the old one, from its begin to its finish, so that clients that trust the old CA alone verify certificates of the new one; its holders get the cross certificate as cross.pem. Its CAs are made with a path length of one.";
      };
      bytes = mkOption {
        type = types.ints.between 16 64;
        default = 32;
        description = "Size of a named-symmetric-key or a random value.";
      };
      nameTemplate = mkOption {
        type = types.strMatching "[a-z0-9-]*[{]time[}][a-z0-9-]*";
        default = "key-{time}";
        description = "Name of a named-symmetric-key; {time} is its creation time.";
      };
      group = mkOption {
        type = types.nullOr materialName;
        default = null;
        description = "Group of materials rotated together.";
      };
    };
  };
  leaf = types.submodule {
    options = {
      from = mkOption {
        type = materialName;
        description = "The x509-ca material that issues the leaf.";
      };
      subject = {
        commonName = mkOption {
          type = celType;
          description = "CEL: the leaf's common name.";
        };
        organizations = mkOption {
          type = types.listOf types.nonEmptyStr;
          default = [ ];
          description = "Organizations of the leaf's subject.";
        };
      };
      dnsNames = mkOption {
        type = types.nullOr celType;
        default = null;
        description = "CEL: a list of the leaf's DNS names.";
      };
      ipAddresses = mkOption {
        type = types.nullOr celType;
        default = null;
        description = "CEL: a list of the leaf's IP addresses.";
      };
      usages = mkOption {
        type = types.nonEmptyListOf (
          types.enum [
            "server"
            "client"
          ]
        );
        description = "What the leaf authenticates.";
      };
      lifetime = mkOption {
        type = lifetime;
        description = "Lifetime of the leaf.";
      };
      renewBefore = mkOption {
        type = types.nullOr lifetime;
        default = null;
        description = "How long before it expires the leaf is issued anew.";
      };
    };
  };
  share = types.submodule {
    options = {
      to = mkOption {
        type = celType;
        description = "CEL over node and role, the roles the image's descriptor declares in chalkos.orchestration.roles: the nodes that receive the share.";
      };
      key = mkOption {
        type = types.listOf types.str;
        default = [ ];
        description = "Materials received with their keys and accepted values; nodeIssuer among them.";
      };
      trust = mkOption {
        type = types.listOf types.str;
        default = [ ];
        description = "Materials received as certificates or public keys alone.";
      };
      leaves = mkOption {
        type = types.listOf types.str;
        default = [ ];
        description = "Leaves issued for each receiving node.";
      };
    };
  };
  declared = lib.attrNames cfg.materials ++ lib.attrNames cfg.leaves;
  renderMaterial =
    m:
    {
      inherit (m) type;
    }
    // lib.optionalAttrs (m.group != null) { inherit (m) group; }
    // {
      "x509-ca" = {
        inherit (m) subject algorithm lifetime;
      }
      // lib.optionalAttrs m.crossSign { crossSign = true; };
      "signing-key" = {
        inherit (m) algorithm;
      };
      "named-symmetric-key" = {
        inherit (m) bytes nameTemplate;
      };
      random = {
        inherit (m) bytes;
      };
    }
    .${m.type};
  renderLeaf =
    l:
    {
      inherit (l) from usages lifetime;
      subject = {
        commonName = l.subject.commonName.__cel;
        inherit (l.subject) organizations;
      };
    }
    // lib.optionalAttrs (l.dnsNames != null) { dnsNames = l.dnsNames.__cel; }
    // lib.optionalAttrs (l.ipAddresses != null) { ipAddresses = l.ipAddresses.__cel; }
    // lib.optionalAttrs (l.renewBefore != null) { inherit (l) renewBefore; };
  json = {
    apiVersion = "secrets.chalkos.dev/v1alpha1";
    inherit (config.chalkos) flavor;
    materials = lib.mapAttrs (_: renderMaterial) cfg.materials;
    leaves = lib.mapAttrs (_: renderLeaf) cfg.leaves;
    shares = map (s: {
      to = s.to.__cel;
      inherit (s) key trust leaves;
    }) cfg.shares;
    inherit (cfg) grantTo;
  };
  # A grant to a unit the image runs nothing as creates an empty unit, as a typo would, so the build
  # checks that each granted unit has ExecStart= in its unit file or a drop-in, as grants.nix does
  # for config kinds.
  grantToCheck = pkgs.runCommand "chalkos-material-grants-check" { } ''
    units=${config.environment.etc."systemd/system".source}
    for unit in ${lib.escapeShellArgs (lib.attrNames cfg.grantTo)}; do
      if ! grep -qs '^ExecStart=' "$units/$unit" "$units/$unit.d"/*.conf; then
        echo "chalkos.secrets.grantTo grants materials to $unit, which runs nothing: neither its unit file nor a drop-in has ExecStart=" >&2
        exit 1
      fi
    done
    touch $out
  '';
  declaresAny = cfg.materials != { } || cfg.leaves != { } || cfg.shares != [ ] || cfg.grantTo != { };
  # What a share names: nodeIssuer, core material, only with key; everything else a declared
  # material in key or trust, or a declared leaf in leaves.
  shareRefusals = lib.concatLists (
    lib.imap0 (
      i: s:
      let
        at = "chalkos.secrets.shares[${toString i}]";
        undeclared = lib.filter (n: n != "nodeIssuer" && !(lib.elem n declared)) (
          s.key ++ s.trust ++ s.leaves
        );
      in
      map (_: "${at}: nodeIssuer is core material a flavor shares only with key") (
        lib.filter (n: n == "nodeIssuer") (s.trust ++ s.leaves)
      )
      ++ map (n: "${at}: ${n} is declared neither as a material nor as a leaf") undeclared
      ++ map (n: "${at}: ${n} is a leaf, which goes in leaves") (
        lib.filter (n: cfg.leaves ? ${n}) (s.key ++ s.trust)
      )
      ++ map (n: "${at}: ${n} is a material, which goes in key or trust") (
        lib.filter (n: cfg.materials ? ${n}) s.leaves
      )
      ++ map (n: "${at}: a ${cfg.materials.${n}.type} has nothing to trust; share ${n} with key") (
        lib.filter (
          n:
          lib.elem (cfg.materials.${n}.type or null) [
            "named-symmetric-key"
            "random"
          ]
        ) s.trust
      )
    ) cfg.shares
  );
in
{
  options.chalkos.secrets = {
    materials = mkOption {
      type = types.attrsOf material;
      default = { };
      description = ''
        Managed materials of the image's flavor by name, which `chalkctl secrets sync` generates
        for each cluster and keeps in the secrets file. A name starts with a lower-case letter and
        holds letters and digits; `nodeIssuer` is core material's.
      '';
    };
    leaves = mkOption {
      type = types.attrsOf leaf;
      default = { };
      description = ''
        Certificates issued for each node that receives them, from an x509-ca material, when
        materials are delivered. They are never stored in the secrets file.
      '';
    };
    shares = mkOption {
      type = types.listOf share;
      default = [ ];
      description = ''
        What the nodes each share's `to` selects receive: materials with their keys (`key`), their
        certificates or public keys alone (`trust`), and leaves issued for each node (`leaves`).
      '';
    };
    grantTo = mkOption {
      type = types.attrsOf (types.listOf types.str);
      default = { };
      description = ''
        The materials and leaves each unit, by its name such as `acmedb.service`, reads as systemd
        credentials: each file of a material is the credential `material_<name>.<file>`, such as
        `material_replicationCA.cert.pem`, in the unit's `$CREDENTIALS_DIRECTORY`. `node` grants
        the node's own certificate and key, `material_node.cert.pem` and `material_node.key.pem`,
        with which a flavor's service talks to other nodes of its cluster as the node does;
        chalkd restarts the unit once the certificate is renewed. The node's public trust, which
        `pkg/nodetrust` reads, is in `/run/chalkos/node`.
      '';
    };
  };

  config = lib.mkMerge [
    {
      # The built-in fact materials: what the node holds of its cluster's materials, as chalkd's
      # index of them on STATE says it, without their secret bytes; null until a delivery brings
      # materials. A kind's state reads it, as `state.fact = "materials"`.
      chalkos.facts.materials.file = "/state/materials/materials.json";

      assertions = [
        {
          assertion = config.chalkos.flavor != null || !declaresAny;
          message = "chalkos.secrets declares materials, but the image has no flavor; set chalkos.flavor";
        }
      ]
      ++ map (message: {
        assertion = false;
        inherit message;
      }) shareRefusals
      ++ lib.mapAttrsToList (name: _: {
        assertion = name != "nodeIssuer" && name != "node";
        message = "chalkos.secrets.materials.${name}: the name is core material's";
      }) cfg.materials
      ++ lib.mapAttrsToList (name: l: {
        assertion = (cfg.materials.${l.from}.type or null) == "x509-ca";
        message = "chalkos.secrets.leaves.${name}: from names ${l.from}, which is no x509-ca material";
      }) cfg.leaves
      ++ lib.concatLists (
        lib.mapAttrsToList (
          unit: names:
          [
            {
              assertion = lib.hasSuffix ".service" unit;
              message = "chalkos.secrets.grantTo.${unit}: a unit name ends in .service";
            }
          ]
          ++ map (n: {
            assertion = n == "node" || lib.elem n declared;
            message = "chalkos.secrets.grantTo.${unit}: ${n} is declared neither as a material nor as a leaf";
          }) names
        ) cfg.grantTo
      )
      ++ lib.mapAttrsToList (name: m: {
        assertion = m.type != "x509-ca" || m.subject != null;
        message = "chalkos.secrets.materials.${name}: an x509-ca names subject.commonName";
      }) cfg.materials
      ++ lib.mapAttrsToList (name: m: {
        assertion = m.type != "x509-ca" || m.algorithm == "ecdsa-p256";
        message = "chalkos.secrets.materials.${name}: the algorithm of an x509-ca is ecdsa-p256";
      }) cfg.materials
      ++ lib.mapAttrsToList (name: m: {
        assertion = m.type == "x509-ca" || !m.crossSign;
        message = "chalkos.secrets.materials.${name}: crossSign applies to an x509-ca alone";
      }) cfg.materials;
    }
    (lib.mkIf (cfg.grantTo != { }) {
      # systemd loads every file of the directory as the credential material_<file>. chalkd writes
      # the directory, empty or not, for every granted unit when it loads the node's config; before
      # that, the credential of SetCredential= stands in for it, which systemd would otherwise fail
      # the unit for.
      systemd.services = lib.mapAttrs' (
        unit: _:
        lib.nameValuePair (lib.removeSuffix ".service" unit) {
          serviceConfig = {
            LoadCredential = [ "material:/run/chalkos/materials/${unit}" ];
            # systemd ignores a SetCredential= of an empty value.
            SetCredential = [ "material:none" ];
          };
        }
      ) cfg.grantTo;
      chalkos.imageDirectory.checks = [ grantToCheck ];
    })
    (lib.mkIf (config.chalkos.flavor != null) {
      environment.etc."chalkos/secrets.json".text = builtins.toJSON json;
      chalkos.imageDirectory.contractFiles."secrets.json" =
        config.environment.etc."chalkos/secrets.json".source;
    })
  ];
}
