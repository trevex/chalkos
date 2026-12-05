# CEL that rules and effects share. A rule reads config and oldConfig, each a config by apiVersion,
# kind and name, and node. chalkosLib.cel adds a __functor to these helpers, so cel "expr" marks
# an expression of an orchestration descriptor; endpointURL gives one.
let
  api = import ./kinds/api.nix;
in
rec {
  # The documents of a kind in the config c by name, none when c holds none of the kind.
  documents =
    c: apiVersion: kind:
    ''(("${apiVersion}" in ${c} && "${kind}" in ${c}["${apiVersion}"]) ? ${c}["${apiVersion}"].${kind} : {})'';
  # The specs of the documents of a kind in c, in the order of their names, so a kind a node holds
  # once compares whatever its document's name.
  specs =
    c: apiVersion: kind:
    "cel.bind(d, ${documents c apiVersion kind}, d.map(n, d[n].spec))";
  # Whether the specs of a kind differ between oldConfig and config.
  specsChanged =
    apiVersion: kind: "${specs "config" apiVersion kind} != ${specs "oldConfig" apiVersion kind}";
  # The URL of the endpointRef ref, CEL that gives one, such as
  # "config.documents.Cluster.spec.endpoint": that of the port it names of the Endpoint it names,
  # read from endpoints. It is a descriptor's CEL, as chalkosLib.cel "…" gives it.
  endpointURL = ref: {
    __cel = "endpoints[(${ref}).endpointRef.name].urls[(${ref}).endpointRef.port]";
  };
  # x as a list: a section or a value of networkd's documents is one, or a list of them.
  oneOrMany = x: "(type(${x}) == list ? ${x} : [${x}])";
  # The names and globs of Name= in the [Match] sections of the Network documents of the config c,
  # each value, or each of a list, as one string between spaces: systemd splits a value at spaces
  # and tabs. A list of names would cost a loop more than a string.
  matchNames =
    c:
    let
      networks = documents c api.apiVersions.networkd "Network";
    in
    ''cel.bind(nets, ${networks}, cel.bind(matches, dyn(nets.map(n, "match" in nets[n].spec ? ${oneOrMany "nets[n].spec.match"} : []).flatten()), " " + dyn(matches.map(m, "name" in m ? ${oneOrMany "m.name"} : []).flatten()).join(" ").replace("\t", " ") + " "))'';
}
