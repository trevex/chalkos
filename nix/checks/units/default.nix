# Checks that run the units' scripts of the test image as on a node, in namespaces of their own,
# one file each: the check of <name>.nix is the check <name>.
{ pkgs, checkLib, ... }:
let
  inherit (pkgs) lib;
  inherit (checkLib) worker unitCheck;
  arguments = {
    inherit
      pkgs
      lib
      checkLib
      worker
      unitCheck
      ;
  };
in
lib.mapAttrs' (
  file: _: lib.nameValuePair (lib.removeSuffix ".nix" file) (import (./. + "/${file}") arguments)
) (removeAttrs (builtins.readDir ./.) [ "default.nix" ])
