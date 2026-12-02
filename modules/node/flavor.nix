# The flavor an image carries beside what every image has, such as Kubernetes. A flavor's module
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
    example = "kubernetes";
    description = ''
      The flavor the image carries, which its flavor module sets, such as `kubernetes` for
      `nixosModules.kubernetes`; null for a plain image. An image carries one flavor at most.
    '';
  };

  config.environment.etc = lib.mkIf (config.chalkos.flavor != null) {
    "chalkos/flavor".text = config.chalkos.flavor + "\n";
  };
}
