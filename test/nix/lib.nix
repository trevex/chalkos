# Helpers of the evaluation tests.
{
  lib,
  flakeLib,
}:
rec {
  # Whether evaluating the value in full fails.
  fails = value: !(builtins.tryEval (builtins.deepSeq value true)).success;
  # Whether the image c fails an assertion whose message holds part.
  refuses = part: c: lib.any (a: !a.assertion && lib.hasInfix part a.message) c.assertions;
  # The image c's /etc/chalkos/<file>, parsed.
  etcJSON =
    file: c:
    builtins.fromJSON (builtins.unsafeDiscardStringContext c.environment.etc."chalkos/${file}".text);
  # Whether the list of packages holds one of the name.
  hasPackage = name: lib.any (p: lib.getName p == name);
  # The metal image worker-metal, without a flavor, with the NixOS modules given.
  worker =
    modules:
    (flakeLib.mkImage {
      name = "worker-metal";
      platform = "metal";
      inherit modules;
    }).nixos.config;
  # The installer with the NixOS modules given.
  installer = modules: (flakeLib.mkInstaller { inherit modules; }).nixos.config;
}
