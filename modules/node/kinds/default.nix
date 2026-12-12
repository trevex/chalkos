# Config kinds: the documents an image accepts at runtime, declared in chalkos.kinds. Each kind
# becomes a JSON Schema in /etc/chalkos/schemas and the image directory's schemas/, against which
# chalkctl and chalkd validate config, and gets a get function that builds chalkcfg commands. The
# image builds only when chalkos-rules accepts the rules of its kinds, facts, outputs, effects and
# diagnostics.
{
  chalkosLib,
  config,
  lib,
  pkgs,
  ...
}:
let
  inherit (chalkosLib.internal) schema api refuse;
  getLib = chalkosLib.internal.get;
  inherit (pkgs.chalkos) chalkcfg chalkos-rules;
  cfg = config.chalkos.kinds;

  # A change rule, of a kind or, in the same shape, of a field.
  ruleModule = {
    options = {
      rule = lib.mkOption {
        type = lib.types.nonEmptyStr;
        example = "self == oldSelf";
        description = "CEL expression that is true for every change the node accepts.";
      };
      message = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        description = "Why a change is refused and what to do instead.";
      };
      messageExpression = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = ''"the rack moves from " + oldSelf + " to " + self'';
        description = "CEL expression that yields the message, with the rule's variables; `message` is used when it fails.";
      };
      takes = lib.mkOption {
        type = lib.types.enum [
          "refuse"
          "reset"
          "reinstall"
        ];
        default = "refuse";
        description = "What a change the rule refuses needs: `refuse` cannot be made, `reset` takes `chalkctl storage reset`, `reinstall` a reinstall of the node.";
      };
      reason = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "ENGINE_CHANGE";
        description = "The reason a refusal by the rule carries to the client, for a refusal a client acts on: `NAME` in the API group of the rule's kind, or `domain/NAME`, NAME in UPPER_SNAKE_CASE. The build refuses another shape.";
      };
      description = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "A Peer keeps its AS number.";
        description = "One sentence on what the rule guards, which the reference pages show and which names the rule when it cannot be evaluated or refuses without a message.";
      };
    };
  };

  # A kind's tuple of spec fields that no two documents share; the schema converter checks the
  # fields and normalisers against the kind's spec.
  uniqueModule = {
    options = {
      by = lib.mkOption {
        type = lib.types.nonEmptyListOf (
          lib.types.either lib.types.nonEmptyStr (
            lib.types.submodule {
              options = {
                field = lib.mkOption {
                  type = lib.types.nonEmptyStr;
                  description = "Name of a field of the spec.";
                };
                as = lib.mkOption {
                  type = lib.types.nullOr lib.types.str;
                  default = null;
                  description = "Normaliser the field's value compares through: `ip`, `cidr`, `host` or `lower`; null compares it as it is.";
                };
              };
            }
          )
        );
        example = [
          "from"
          "to"
        ];
        description = "Fields of the spec whose values together no two documents share.";
      };
      hint = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "give each pair of zones one policy";
        description = "What to do instead, which ends the refusal.";
      };
    };
  };

  # The files of the image chalkos-rules checks, laid out as it reads them; units holds every
  # systemd unit of the image, the upstream ones among them.
  rulesImage = pkgs.linkFarm "chalkos-rules-image" (
    {
      inherit schemas;
      "facts.json" = config.system.build.chalkosFacts;
      "effects.json" = config.system.build.chalkosEffects;
      "services.json" = config.system.build.chalkosServices;
      "outputs.json" = config.system.build.chalkosOutputs;
      "validators.json" = config.system.build.chalkosValidators;
      "diagnostics.json" = config.system.build.chalkosDiagnostics;
      units = config.environment.etc."systemd/system".source;
    }
    # The platform the tests translate their configs for.
    // lib.optionalAttrs (config.chalkos.platform.name != null) {
      platform = pkgs.writeText "platform" config.chalkos.platform.name;
    }
    // lib.optionalAttrs (config.system.build ? chalkosNodeCertificate) {
      "node-certificate.json" = config.system.build.chalkosNodeCertificate;
    }
    // lib.optionalAttrs (config.system.build ? chalkosStatusFiles) {
      "status-files.json" = config.system.build.chalkosStatusFiles;
    }
  );
  # The image builds only when every rule of its schemas and of its effects compiles, within the
  # cost limit, and reads facts the image declares, its effects act on units and outputs it
  # defines, each output and validator is a program of the image's store that reads kinds the
  # image gives its programs, and chalkd can run each of its diagnostics. The tests of
  # chalkos.tests render the outputs and run the validators.
  rulesCheck = pkgs.runCommand "chalkos-rules-check" { nativeBuildInputs = [ chalkos-rules ]; } ''
    chalkos-rules check ${rulesImage}
    touch $out
  '';

  kindModule =
    { name, config, ... }:
    {
      options = {
        group = lib.mkOption {
          type = lib.types.strMatching "[a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)+";
          example = "bgp.example.org";
          description = "API group of the kind: a DNS name its author controls, as for Kubernetes custom resources.";
        };
        version = lib.mkOption {
          type = lib.types.strMatching "v[0-9]+((alpha|beta)[0-9]+)?";
          example = "v1alpha1";
          description = "API version of the kind. An incompatible change to the spec is a new version.";
        };
        multiple = lib.mkOption {
          type = lib.types.bool;
          default = false;
          description = "Whether a node's config may hold more than one document of the kind.";
        };
        description = lib.mkOption {
          type = lib.types.nullOr lib.types.str;
          default = null;
          example = "The rack the node is mounted in.";
          description = "Sentence that says what a document of the kind is for, which the kind's schema carries as its description.";
        };
        builtin = lib.mkOption {
          type = lib.types.bool;
          default = false;
          internal = true;
          description = "Whether chalkos declares the kind itself; only such kinds may use the groups chalkos.dev and *.chalkos.dev.";
        };
        withheld = lib.mkOption {
          type = lib.types.bool;
          default = false;
          description = "Whether the node keeps the kind's documents out of the world-readable config below /run/chalkos/config: only the units granted the kind get them, whole, as the credentials `document_<Kind>.<name>.json`, and no output or validator reads them; an effect fires on their changes. A kind whose spec embeds an object of `chalkosLib.types.embeddedObject`, which may be a Secret, must set it. The kind's schema declares it as `withheld` in its `x-chalkos-kind`.";
        };
        state = lib.mkOption {
          type = lib.types.nullOr (
            lib.types.submodule {
              options = {
                fact = lib.mkOption {
                  type = lib.types.strMatching "[a-z][A-Za-z0-9]*";
                  example = "materials";
                  description = "Fact of `chalkos.facts` that is null until the node holds the state of the kind's flavor, such as the cluster it joined.";
                };
                description = lib.mkOption {
                  type = lib.types.strMatching "[^\"\\\\[:cntrl:]]+";
                  example = "the node holds its materials";
                  description = "What holding the state means, as the generated rules' messages say it after \"fixed once\"; without quotes, backslashes or line breaks.";
                };
                remedy = lib.mkOption {
                  type = lib.types.strMatching "[^\"\\\\[:cntrl:]]+";
                  default = "reinstall the node";
                  example = "reinstall the node into a new cluster";
                  description = "What the user does instead of keeping the value, as the generated rules' messages say it after \"so keep it, or\"; without quotes, backslashes or line breaks.";
                };
              };
            }
          );
          default = null;
          description = ''
            State of the kind's flavor on a node, from which the fields that
            `chalkosLib.mkOption` marks `fixed = "node"` keep their value: each such field gets the
            rule `facts.<fact> == null || self == oldSelf`, whose message names the field. A field
            marked `fixed = "node"` in a kind without a state fails the evaluation.
          '';
        };
        spec = lib.mkOption {
          type = lib.types.attrsOf lib.types.raw;
          default = { };
          example = lib.literalExpression ''
            {
              asn = lib.mkOption { type = lib.types.ints.u32; description = "Local AS number."; };
            }
          '';
          description = ''
            Option declarations of the document's `spec`, as under a module's `options`. They are
            converted into the kind's JSON Schema: an option without a default is required, and
            `description`, `default` and `example` carry over. A field declares change rules with
            `chalkosLib.mkOption { …; rules = [ { rule = "self == oldSelf"; message = "…"; } ]; }`,
            in the shape of `rules`, where `self` is the field's new value and `oldSelf` its value in
            the running config. `chalkosLib.mkOption`'s `unique` declares values that must not
            repeat, among the node's documents of the kind or within one list, and its `maxItems`
            the most items a list holds.
          '';
        };
        rules = lib.mkOption {
          type = lib.types.listOf (lib.types.submodule ruleModule);
          default = [ ];
          example = lib.literalExpression ''
            [
              {
                rule = "size(documents) <= 1";
                message = "a node is in one rack";
              }
            ]
          '';
          description = ''
            Change rules over the node's documents of the kind, CEL expressions that are true for
            every config the node accepts. `documents` and `oldDocuments` map document names to
            the documents of the kind in the delivered config and in the running one; `config`,
            `oldConfig`, `node` and `facts` are as for every rule. A rule that is false
            refuses the config, or says it takes a reset or a reinstall.
          '';
        };
        specRules = lib.mkOption {
          type = lib.types.listOf (lib.types.submodule ruleModule);
          default = [ ];
          example = lib.literalExpression ''
            [
              {
                rule = "self.neighbours.all(n, n.address != document(\"Peer\", self.peer).spec.address)";
                message = "a neighbour has the peer's own address; list the peer's neighbours alone";
              }
            ]
          '';
          description = ''
            Change rules of each document's spec, in the shape of `rules`. `self` is the spec of
            one delivered document and `oldSelf` the spec of the running config's document of the
            same name, as for a field's rules; `config`, `oldConfig`, `node` and `facts` are
            as for every rule. A rule here compares the fields of one document, a list with
            another list among them, at the cost of a loop less than the same rule over
            `documents`. Its message starts with the kind, the document's name and `spec`.
          '';
        };
        unique = lib.mkOption {
          type = lib.types.listOf (lib.types.submodule uniqueModule);
          default = [ ];
          example = lib.literalExpression ''
            [
              {
                by = [ "from" "to" ];
                hint = "give each pair of zones one policy";
              }
            ]
          '';
          description = ''
            Tuples of the spec's fields that no two of the node's documents of the kind share.
            chalkctl and chalkd refuse a config in which two documents hold the same values in
            all of `by`'s fields. A field of `by` is a field name or `{ field; as; }`, where `as`
            normalises the value before the comparison: `ip`, `cidr`, `host` or `lower`. `hint`
            ends the refusal with what to do instead. A single field's values, and those of list
            items, are declared unique with `chalkosLib.mkOption`'s `unique`.
          '';
        };
        dir = lib.mkOption {
          type = lib.types.str;
          readOnly = true;
          default = "/run/chalkos/config/${config.group}/${name}";
          defaultText = lib.literalExpression ''"/run/chalkos/config/''${group}/<kind>"'';
          description = "Directory on the running node that holds the node's documents of the kind, one JSON file per document.";
        };
        get = lib.mkOption {
          type = lib.types.functionTo lib.types.str;
          readOnly = true;
          default = getLib.command {
            inherit chalkcfg;
            kind = name;
            inherit (config) spec;
          };
          defaultText = lib.literalMD "a function of `{ name ? null, path ? null, output ? null }`";
          example = lib.literalExpression ''
            config.chalkos.kinds.Rack.get { name = "rack"; path = "spec.location"; }
            # "/nix/store/…-chalkcfg-0.1.0/bin/chalkcfg get Rack rack -o 'jsonpath={.spec.location}'"
          '';
          description = ''
            Builds a command that prints the node's documents of the kind with chalkcfg:
            every document, one a line, or the one `name` names, such as `rack`. `path`, such as
            `spec.location`, prints one field and must follow the kind's options, or the
            evaluation fails and lists the fields where it went wrong. `output` passes `json`,
            `yaml`, `jsonpath=<expression>` or `go-template=<template>` instead of a path. A
            document without the field fails the command with status 1. A unit's `ExecStart=`
            takes the command as it is; systemd expands `$` and `%` there, so a command that holds
            either needs each written twice. [chalkcfg prints one field](../build/read-config.md#chalkcfg-prints-one-field)
            gives the path's syntax, its order over attribute sets and the keys it cannot address.
          '';
        };
      };
    };

  # Kind names follow Kubernetes: upper camel case.
  badNames = lib.filter (kind: builtins.match "[A-Z][A-Za-z0-9]*" kind == null) (lib.attrNames cfg);
  takenNames = lib.filter (kind: lib.elem kind api.networkdKinds) (lib.attrNames cfg);
  reservedGroups = lib.filter (kind: cfg.${kind}.group == api.groups.networkd) (lib.attrNames cfg);
  chalkosGroups = lib.filter (kind: !cfg.${kind}.builtin && api.coreGroup cfg.${kind}.group) (
    lib.attrNames cfg
  );
  # What is wrong with the kinds' names and groups.
  nameProblems =
    map (
      kind: "chalkos.kinds.${kind}: a kind's name must match [A-Z][A-Za-z0-9]*, as Kubernetes kinds do"
    ) badNames
    ++ map (
      kind: "chalkos.kinds.${kind}: the name is taken by chalkos's networkd kind of the same name"
    ) takenNames
    ++ map (
      kind:
      "chalkos.kinds.${kind}: the group ${api.groups.networkd} is reserved for chalkos's networkd kinds"
    ) reservedGroups
    ++ map (
      kind:
      "chalkos.kinds.${kind}: the group ${cfg.${kind}.group} is reserved: ${lib.concatStringsSep ", " (lib.attrValues api.groups)} and the subdomains of all but chalkos.dev hold chalkos's own kinds"
    ) chalkosGroups;
  kinds = refuse nameProblems (
    lib.mapAttrsToList (kind: k: {
      inherit kind;
      inherit (k)
        group
        version
        multiple
        spec
        rules
        specRules
        unique
        description
        withheld
        state
        ;
    }) cfg
  );

  # The schema of each kind of chalkos.kinds, by file name.
  kindSchemas = schema.resolveRefs (
    lib.listToAttrs (map (k: lib.nameValuePair (schema.fileName k) (schema.kindSchema k)) kinds)
  );
  schemas = pkgs.runCommand "chalkos-schemas" { } ''
    mkdir $out
    cp ${config.system.build.chalkosNetworkdSchemas}/*.json $out/
    ${lib.concatStrings (
      lib.mapAttrsToList (file: s: ''
        cp ${pkgs.writeText file (builtins.toJSON s)} $out/${file}
      '') kindSchemas
    )}
  '';
in
{
  imports = [
    ./builtin
    ./facts.nix
    ./networkd.nix
  ];

  options.chalkos.kinds = lib.mkOption {
    type = lib.types.attrsOf (lib.types.submodule kindModule);
    default = { };
    description = ''
      Config kinds the image accepts, by kind name. A node's config is a set of documents of
      these kinds; chalkctl and chalkd validate each against the kind's schema.
    '';
  };

  config = {
    system.build.chalkosSchemas = schemas;
    system.build.chalkosKindSchemas = kindSchemas;
    system.build.chalkosRulesCheck = rulesCheck;
    system.build.chalkosRulesImage = rulesImage;
    chalkos.imageDirectory.checks = [ rulesCheck ];
    environment.etc."chalkos/schemas".source = schemas;
  };
}
