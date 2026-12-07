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
    networkdKinds
    documentName
    plainName
    normalisers
    reason
    reasonForm
    ;
  # One of chalkos's groups or a subdomain of one but chalkos.dev: a group of chalkos's core kinds,
  # which no extension declares kinds in. The other subdomains of chalkos.dev are open to
  # extensions. pkg/constants.CoreGroup is the same test in Go.
  coreGroup =
    group:
    builtins.any (g: group == g || g != constants.groups.core && hasSuffix ".${g}" group) (
      builtins.attrValues constants.groups
    );
  apiVersions = builtins.mapAttrs (_: group: "${group}/${constants.version}") constants.groups;
}
