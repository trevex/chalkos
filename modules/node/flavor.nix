# The flavor an image carries beside what every image has. A flavor's module
# sets chalkos.flavor to its name, and the image holds /etc/chalkos/flavor, the name and a line
# break, from which chalkd learns the flavor whose API it serves. An image carries one flavor at
# most: two flavor modules fail the option's own merge, which names both.
{
  chalkosLib,
  config,
  lib,
  ...
}:
let
  image = chalkosLib.internal.imageText config.chalkos.image.name;
in
{
  options.chalkos.flavor = lib.mkOption {
    type = lib.types.nullOr lib.types.str // {
      merge =
        loc: defs:
        let
          named = lib.filter (d: d.value != null) defs;
          values = lib.unique (map (d: d.value) named);
        in
        if values == [ ] then
          null
        else if lib.length values > 1 then
          throw "${image} sets ${lib.showOption loc} to the ${lib.concatStringsSep " and " (lib.sort lib.lessThan values)} flavors; an image carries one flavor at most. Definition values:${lib.options.showDefs named}"
        else
          lib.head values;
    };
    default = null;
    example = "chalktest";
    description = ''
      The flavor the image carries, which its flavor module sets; null for a plain image. An image
      carries one flavor at most.
    '';
  };

  options.chalkos.flavorFacts = lib.mkOption {
    type = lib.types.nullOr (lib.types.attrsOf lib.types.anything);
    default = null;
    example = lib.literalExpression ''{ kubernetes = "1.37.3"; }'';
    description = ''
      The facts of the image's flavor: a JSON object the image carries as
      /etc/chalkos/flavor-facts.json and its contract as `flavor-facts.json`, which a node's
      `Contract` serves and orchestration expressions read as `node.image`. Null for a flavor
      without facts. It needs `chalkos.flavor`.
    '';
  };

  config = lib.mkMerge [
    (lib.mkIf (config.chalkos.flavor != null) {
      environment.etc."chalkos/flavor".text = config.chalkos.flavor + "\n";
    })
    (lib.mkIf (config.chalkos.flavorFacts != null) {
      assertions = [
        {
          assertion = config.chalkos.flavor != null;
          message = "${image} sets chalkos.flavorFacts, but carries no flavor; set chalkos.flavor in the flavor's module";
        }
      ];
      environment.etc."chalkos/flavor-facts.json".text = builtins.toJSON config.chalkos.flavorFacts;
      chalkos.imageDirectory.contractFiles."flavor-facts.json" =
        config.environment.etc."chalkos/flavor-facts.json".source;
    })
  ];
}
