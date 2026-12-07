# The API groups of chalkos's own kinds, their version and apiVersions, the groups the chalkos
# project keeps for its flavors, networkd's kinds, the
# patterns of names, the normalisers of uniqueness declarations and the shape of a change rule's
# reason, from
# pkg/constants/constants.json, which chalkos's Go code embeds too. Rules name kinds by
# apiVersion from here rather than from config.chalkos.kinds.<Kind>, since some kinds, such as
# Flannel, exist only on some images.
let
  hasSuffix =
    suffix: s:
    let
      n = builtins.stringLength s;
      m = builtins.stringLength suffix;
    in
    n >= m && builtins.substring (n - m) m s == suffix;
  constants = builtins.fromJSON (builtins.readFile ../../pkg/constants/constants.json);
in
{
  inherit (constants)
    version
    groups
    flavorGroups
    networkdKinds
    documentName
    plainName
    normalisers
    reason
    reasonForm
    ;
  # chalkos.dev or one of its subdomains outside flavorGroups, the subtrees the chalkos project
  # keeps for its own flavors (router.chalkos.dev for chalkos-router, k8s.chalkos.dev for
  # chalk8s): a group of chalkos's core kinds, which no extension declares kinds in.
  # pkg/constants.CoreGroup is the same test in Go.
  coreGroup =
    group:
    (group == "chalkos.dev" || hasSuffix ".chalkos.dev" group)
    && !(builtins.any (f: group == f || hasSuffix ".${f}" group) constants.flavorGroups);
  apiVersions = builtins.mapAttrs (_: group: "${group}/${constants.version}") constants.groups;
}
