# chalkosLib, the module argument every image's NixOS modules get, and the flake's lib besides
# mkImage and mkImages: the types of extension kinds' fields, the renderers of chalkos.outputs, the
# validators of chalkos.validators and the common effects. It holds no store paths, since lib does
# not depend on pkgs: a renderer is a value that chalkos.outputs.<name>.render turns into its
# program's command, as a validator is for chalkos.validators.<name>.program.
{ lib }:
let
  kindTypes = import ./kinds/types.nix { inherit lib; };
  api = import ./kinds/api.nix;
  # The kinds an image declares: the attributes of its chalkos.kinds, given as kinds, and
  # networkd's.
  declaredKinds = kinds: lib.attrNames kinds ++ api.networkdKinds;
  refuseLib = import ./refuse.nix { inherit lib; };
  kindCheck = import ./kinds/check.nix {
    inherit lib declaredKinds;
    inherit (refuseLib) refuse;
  };
  # An effect that acts on units when one of outputs or the documents of one of kinds changed.
  effectOn =
    action:
    {
      outputs ? [ ],
      kinds ? [ ],
    }:
    units: {
      inherit outputs kinds;
      ${action} = units;
    };
  # A unit's mount namespace in which no file system but the store lets a file run as a program.
  noExec = {
    NoExecPaths = [ "/" ];
    ExecPaths = [ "/nix/store" ];
  };
  # The sandbox of a service: no capabilities, Unix sockets alone, no new privileges, a read-only
  # system, no devices, no home and a private /tmp, kernel settings, modules, logs, cgroups, clock
  # and host name out of reach, no namespaces, realtime scheduling or set-user-ID files, the
  # system calls of a system service of the native architecture, and programs from the store
  # alone. A unit widens CapabilityBoundingSet and RestrictAddressFamilies to what it needs, and
  # names the paths it writes in ReadWritePaths.
  hardened = noExec // {
    CapabilityBoundingSet = [ "" ];
    RestrictAddressFamilies = [ "AF_UNIX" ];
    NoNewPrivileges = true;
    ProtectSystem = "strict";
    ProtectHome = true;
    PrivateTmp = true;
    PrivateDevices = true;
    ProtectKernelTunables = true;
    ProtectKernelModules = true;
    ProtectKernelLogs = true;
    ProtectControlGroups = true;
    ProtectClock = true;
    ProtectHostname = true;
    RestrictNamespaces = true;
    RestrictRealtime = true;
    RestrictSUIDSGID = true;
    LockPersonality = true;
    MemoryDenyWriteExecute = true;
    SystemCallArchitectures = "native";
    SystemCallFilter = [ "@system-service" ];
  };
  # The sandbox of a unit that runs as root but needs no capability and no network: Unix
  # sockets alone, which stay reachable on a read-only system and from the private network
  # namespace, as it hides abstract sockets alone; no home; kernel tunables, modules and
  # cgroups out of reach; and the system calls of a system service of the native
  # architecture. Programs run from the store alone. As root, the unit may still ask systemd
  # over its socket to start any unit.
  rootNoCaps = noExec // {
    CapabilityBoundingSet = "";
    NoNewPrivileges = true;
    PrivateNetwork = true;
    RestrictAddressFamilies = [ "AF_UNIX" ];
    ProtectSystem = "strict";
    ProtectHome = true;
    ProtectKernelTunables = true;
    ProtectKernelModules = true;
    ProtectControlGroups = true;
    SystemCallFilter = [ "@system-service" ];
    MemoryDenyWriteExecute = true;
    LockPersonality = true;
    RestrictRealtime = true;
    SystemCallArchitectures = "native";
  };
  # The type of a command option: a list of the program and its arguments, each a string or a
  # package, whose path it stands for; a string, split at white space; or a package, whose path is
  # the program. argv turns a value of it into the list chalkd runs, so no argument of a list is
  # split.
  commandType =
    lib.types.either (lib.types.coercedTo lib.types.package toString lib.types.nonEmptyStr) (
      lib.types.nonEmptyListOf (lib.types.coercedTo lib.types.package toString lib.types.str)
    )
    // {
      description = "list of a program and its arguments, command or package";
    };
  # A duration as Go's time.ParseDuration reads it, such as 10s, 2m or 1h.
  duration = lib.types.strMatching "[0-9]+(ms|s|m|h)" // {
    name = "duration";
    description = "duration such as 10s, 2m or 1h";
  };
  # The JSON Schema of an operation's arguments, options by name, as chalkctl makes flags of them.
  argsSchema =
    args:
    let
      typeOf =
        name: t:
        if t.name == "str" then
          { type = "string"; }
        else if t.name == "bool" then
          { type = "boolean"; }
        else if t.name == "int" then
          { type = "integer"; }
        else if t.name == "duration" then
          {
            type = "string";
            format = "duration";
          }
        else if t.name == "listOf" && t.nestedTypes.elemType.name == "str" then
          {
            type = "array";
            items.type = "string";
          }
        else
          throw "chalkosLib.operation: argument ${name} is ${t.description}; operations take bool, int, str, a list of str or a duration";
      property =
        name: o:
        typeOf name o.type
        // lib.optionalAttrs (o ? default) { inherit (o) default; }
        // lib.optionalAttrs (o ? description && o.description != null) { inherit (o) description; };
    in
    {
      type = "object";
      properties = lib.mapAttrs property args;
    };
  # The program and arguments of a value of commandType. builtins.split drops the store paths a
  # string refers to, so each word of a string refers to those of the whole string.
  argv =
    command:
    if lib.isList command then
      command
    else
      map (lib.addContextFrom command) (
        lib.filter (w: lib.isString w && w != "") (builtins.split "[[:space:]]+" command)
      );
in
{
  types = {
    inherit duration;
    inherit (kindTypes)
      ref
      secretRef
      endpointRef
      address
      prefix
      portRange
      imageReference
      ;
  };

  # lib.mkOption, for a field of a kind, with the field's change rules: each { rule; message or
  # messageExpression; takes ? "refuse"; description ? null; }, as a kind's rules are; and the
  # values that must not repeat: true, or one or a list of { across ? "kind" or "list"; by ? [
  # field or { field; as ? null; } ]; as ? null; hint ? null; }; and maxItems, the most items a
  # list holds, which bounds what a rule that loops over the list costs; and fixed, "node",
  # "cluster" or both in a list: "node" keeps the field's value once the node holds the state of
  # the field's kind, through a generated rule, and "cluster" marks the field as one that every
  # node of a cluster holds alike, which chalkctl compares across a cluster. The
  # schema converter checks unique, maxItems and fixed against the field's type and place.
  mkOption =
    {
      rules ? [ ],
      unique ? false,
      maxItems ? null,
      fixed ? null,
      ...
    }@args:
    lib.mkOption (
      removeAttrs args [
        "rules"
        "unique"
        "maxItems"
        "fixed"
      ]
    )
    // lib.optionalAttrs (rules != [ ]) { "x-chalkos-rules" = rules; }
    // lib.optionalAttrs (unique != false) { "x-chalkos-unique" = unique; }
    // lib.optionalAttrs (maxItems != null) { "x-chalkos-maxItems" = maxItems; }
    // lib.optionalAttrs (fixed != null) { "x-chalkos-fixed" = fixed; };

  render = {
    # A Go text/template, which writes the file named as the template less .tmpl; a missing or
    # null key prints as nothing.
    template = path: { template = path; };
    # A jq program, whose output, raw for a string, writes the file named as the program less .jq.
    jq = path: { jq = path; };
    # The documents of kinds as they are, each as <Kind>/<name>.json.
    documents = kinds: { documents = kinds; };
  };

  check = {
    # A command and its arguments, run once, with $OUT in the arguments replaced by the output's
    # directory.
    run = argv: { run = argv; };
    # A command and its arguments, run once for every file of the output that glob matches, with
    # $FILE in the arguments replaced by the file's path and $OUT by the output's directory.
    each = glob: argv: {
      each = glob;
      run = argv;
    };
  };

  validate = {
    # A jq program that reads the input of the documents by kind and makes the report of refusals.
    jq = path: { jq = path; };
  };

  restartOn = effectOn "restart";
  reloadOn = effectOn "reload";

  # The sandboxes of units: noExec lets programs run from the store alone, hardened adds a
  # service's sandbox without capabilities, which a unit widens as it needs, and rootNoCaps is the
  # sandbox of a unit that runs as root but needs no capability and no network.
  sandbox = {
    inherit noExec hardened rootNoCaps;
  };

  # CEL that rules and effects share: the documents, specs and specsChanged of a kind by
  # apiVersion, oneOrMany, and matchNames of networkd's Network documents. Called with an
  # expression, it marks the expression as a descriptor's CEL: a step's argument given as
  # cel "target.name" is evaluated, one given as a Nix value is that value.
  cel = import ./cel.nix // {
    __functor = _: expr: { __cel = expr; };
  };

  # A hook of chalkos.hooks: a program built with pkg/hook, or a built-in hook of chalkd's plugin
  # for the image's flavor, with the role a caller needs and the program's sandbox, which widens
  # chalkd's floor for hook units.
  hook =
    {
      program ? null,
      builtin ? false,
      role ? "operator",
      sandbox ? hardened,
    }:
    {
      inherit
        program
        builtin
        role
        sandbox
        ;
    };

  # Where a step of chalkos.orchestration runs: on the node it is about, on one node expr selects,
  # which the engine picks and keeps, or on every node expr selects. An operation's step runs on
  # one node or every node its expression selects over their declared roles, or in chalkctl, as
  # an engine primitive: engine.issue issues a leaf from a managed x509-ca material of the cluster,
  # engine.render renders a Go text/template, whose file is read into the descriptor.
  on = {
    target = "target";
    anyOf = expr: { anyOf = expr; };
    each = expr: { each = expr; };
    engine = {
      issue =
        {
          name,
          from,
          subject,
          validity,
          usages ? [ "client" ],
          output ? null,
        }:
        {
          inherit name;
          engine = "issue";
          issue = {
            inherit
              from
              usages
              subject
              validity
              ;
          };
        }
        // lib.optionalAttrs (output != null) { inherit output; };
      render =
        {
          template,
          values ? { },
          name ? "render",
          output ? null,
        }:
        {
          inherit name;
          engine = "render";
          render = {
            template = if lib.isPath template then builtins.readFile template else template;
            inherit values;
          };
        }
        // lib.optionalAttrs (output != null) { inherit output; };
    };
  };

  # An operation of chalkos.orchestration.operations: a chalkctl command of the flavor, run as
  # chalkctl <flavor> <name>. args are options, as lib.mkOption declares them, whose types become
  # the operation's flags: bool, int, str, a list of str or chalkosLib.types.duration; an argument
  # called maxMoves is the flag --max-moves and args.maxMoves in CEL. steps call hooks
  # (hooks.<name>.on (on.anyOf …) { … }) or the engine (on.engine.issue, on.engine.render), in
  # order. cli marks an operation only chalkctl runs.
  operation =
    {
      help,
      args ? { },
      steps,
      cli ? false,
    }:
    {
      inherit help steps cli;
      args = argsSchema args;
    };

  # The config files of the directory dir, YAML or JSON, as tests of chalkos.tests named
  # <prefix>-<the file's name without its extension>, each with the file as its config alone:
  # a test that the image accepts the config, renders every output from it and passes the
  # outputs' checks. Two files that give one name, such as a.yaml and a.json, are refused.
  exampleTests =
    prefix: dir:
    let
      # The name of the file's test, or null for a file that is no config file.
      testName =
        file:
        let
          m = builtins.match "(.*)\\.(yaml|yml|json)" file;
        in
        if m == null then null else "${prefix}-${lib.head m}";
      files = lib.attrNames (
        lib.filterAttrs (file: type: type == "regular" && testName file != null) (builtins.readDir dir)
      );
      byName = lib.groupBy testName files;
      clashes = lib.filterAttrs (_: fs: lib.length fs > 1) byName;
    in
    refuseLib.refuse (lib.mapAttrsToList (
      name: fs: "${toString dir}: ${lib.concatStringsSep " and " fs} both give the test ${name}"
    ) clashes) (lib.mapAttrs (_: fs: { config = dir + "/${lib.head fs}"; }) byName);

  # A test of chalkos.tests that runs the engine against a fake cluster of nodes, in virtual time,
  # and compares the run's trail with the file expect. Each node has its config file and the facts
  # its flavor's facts hook answers, status.<flavor>; hooks and health script the hooks' answers.
  # Its arguments are the options of chalkos.tests.<name>.orchestration.
  orchestrationTest = args: { orchestration = args; };

  # What chalkos's own modules share, which extensions do not call.
  internal =
    refuseLib
    // kindCheck
    // rec {
      inherit
        api
        kindTypes
        declaredKinds
        ;
      # The version of secrets.pub.json chalkos reads.
      secretsVersion = import ./secrets-version.nix;
      schema = import ./kinds/schema.nix { inherit lib; };
      get = import ./kinds/get.nix { inherit lib; };
      # The fields that make a kind of the group a built-in one.
      builtin = group: {
        inherit group;
        inherit (api) version;
        builtin = true;
      };
      # The option <name>.enable of a feature of a flavor's images, on unless default is false,
      # beside options, the feature's other options. Its description says that the flavor's images
      # carry `carries` and accept the kinds named, if any; flavor is the flavor as the description
      # names it, such as router. enable also carries the declaration as chalkosFeature, from which
      # the documentation's features tables are generated.
      feature =
        flavor: name:
        {
          carries,
          kinds ? [ ],
          default ? true,
          options ? { },
        }:
        let
          names = map (k: "`${k}`") kinds;
          kindsText =
            if lib.length names == 1 then
              "the kind ${lib.head names}"
            else
              "the kinds ${lib.concatStringsSep ", " (lib.init names)} and ${lib.last names}";
          accepts = lib.optionalString (kinds != [ ]) " and accept ${kindsText}";
          how =
            if default then
              "set it false in an image's modules to leave the feature out of it."
            else
              "set it true in an image's modules to add the feature to it.";
        in
        {
          ${name} = options // {
            enable =
              lib.mkOption {
                type = lib.types.bool;
                inherit default;
                description = "Whether ${flavor} images carry ${carries}${accepts}. Only with the ${flavor} flavor; ${how}";
              }
              // {
                chalkosFeature = {
                  inherit carries kinds default;
                };
              };
          };
        };
      # feature of a flavor whose features an image may leave out are those of the list features,
      # which listName names, such as routerLib.features: the tests build an image without each.
      # A name missing from the list fails the evaluation.
      flavorFeature =
        flavor: listName: features: name: args:
        refuseLib.refuse (lib.optional (
          !lib.elem name features
        ) "the ${flavor} feature ${name} is missing from ${listName}") (feature flavor name args);
      inherit commandType argv;
      # The names of chalkos's flavors, those of the flake's nixosModules.
      flavorNames = lib.attrNames (import ./flavors.nix);
      # The type of a program option: a value of commandType, or an attribute set of a builder,
      # such as chalkosLib.render's, which the option's module checks.
      programType =
        builders:
        lib.types.either commandType (lib.types.attrsOf lib.types.raw)
        // {
          description = "list of a program and its arguments, command, package or ${builders} value";
        };
      # A DNS name: letters, digits, dots and dashes, starting and ending with a letter or digit.
      dnsName = "[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?";
    };
}
