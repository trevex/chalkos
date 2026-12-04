# The image directory mkImage returns: the raw image with slot A labelled by its root hash,
# repart's report, the system region's repart definitions, the schemas, the facts of the image's
# flavor, metadata.json, and the contract files of chalkos.imageDirectory.contractFiles, such as a
# flavored image's orchestration.json and hooks.json. Its build fails when the image leaves no room for the next one, or
# when a derivation of chalkos.imageDirectory.checks fails, such as the image's rules check.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.chalkos.disk;
  # An image leaves room for the next one: the build fails when the store's data takes more than
  # 80% of a slot, its hash tree more than 80% of the slot's verity partition, or the UKIs the ESP
  # holds more than 80% of it. That is three UKIs on an image that is upgraded, both slots' and an
  # upgrade's temporary file, and one otherwise.
  fits =
    let
      name = lib.defaultTo config.image.repart.name config.chalkos.image.name;
      image = config.system.build.image;
    in
    pkgs.runCommand "${name}-fits"
      {
        nativeBuildInputs = [ pkgs.chalkos.image-size ];
        ukis = if cfg.storeSize == null then 1 else 3;
        storeSize = lib.defaultTo "-" cfg.storeSize;
        storeVeritySize = lib.defaultTo "-" cfg.storeVeritySize;
        inherit (cfg) espSize;
      }
      ''
        chalkos-image-size fits ${name} ${image}/${config.image.fileName} ${image}/repart-output.json \
          ${config.system.build.uki}/${config.system.boot.loader.ukiFile} "$ukis" "$storeSize" "$storeVeritySize" "$espSize"
        touch $out
      '';
  # What chalkctl reads about an image before it validates config or installs it; the root hash
  # is added from systemd-repart's output once the image is built. The revision, tag and
  # annotations reach metadata.json alone, never the store, so they change no root hash.
  metadataFields = pkgs.writeText "chalkos-metadata.json" (
    builtins.toJSON {
      schemaVersion = 0;
      inherit (config.system.image) id;
      inherit (config.chalkos.provenance) revision tag;
      name = config.chalkos.image.name;
      platform = config.chalkos.platform.name;
      # The flavor the image carries, null for a plain image; chalkctl refuses an image whose
      # flavor is not its cluster's.
      inherit (config.chalkos) flavor;
      inherit (config.chalkos.imageDirectory) annotations;
    }
  );
  provenance = config.chalkos.provenance;
  # The OS CA certificate the image carries as /etc/chalkos/os-ca.crt, in PEM, or null. Clients
  # read it before they boot the image, to refuse one whose OS CA is not their cluster's. The store
  # holds the certificate as that file already, so metadata.json naming it changes no root hash.
  osCA =
    if config.chalkos.maintenance.osCA == null then
      "--argjson osCA null"
    else
      "--rawfile osCA ${config.environment.etc."chalkos/os-ca.crt".source}";
  metadata =
    pkgs.runCommand "${config.image.repart.name}-metadata.json" { nativeBuildInputs = [ pkgs.jq ]; }
      ''
        jq --slurpfile repart ${config.system.build.image}/repart-output.json ${osCA} \
          '. + { rootHash: ([$repart[0][] | .roothash // empty] | first), osCA: $osCA }' \
          ${metadataFields} > $out
      '';
  # The flavor's facts as facts/<flavor>.json.
  facts = pkgs.linkFarm "${config.image.repart.name}-facts" (
    lib.mapAttrsToList (flavor: path: {
      name = "${flavor}.json";
      inherit path;
    }) config.chalkos.imageDirectory.facts
  );
in
{
  options.chalkos.imageDirectory.facts = lib.mkOption {
    type = lib.types.attrsOf lib.types.path;
    default = { };
    description = ''
      The facts of the image's flavor by flavor name, each a JSON file the image directory holds as
      `facts/<flavor>.json`. chalkctl reads them with the schemas and checks config against both,
      as a node does against those of its image. A flavor without facts sets none.
    '';
  };

  options.chalkos.imageDirectory.contractFiles = lib.mkOption {
    type = lib.types.addCheck (lib.types.attrsOf lib.types.path) (
      files: lib.all (name: builtins.match "[a-z0-9-]+\\.json" name != null) (lib.attrNames files)
    );
    default = { };
    internal = true;
    description = ''
      Further files of the image's contract by name, each linked at the image directory's root,
      such as the `orchestration.json` and `hooks.json` of `chalkos.orchestration`. A name is
      lower-case letters, digits and dashes, and `.json`.
    '';
  };

  options.chalkos.imageDirectory.checks = lib.mkOption {
    type = lib.types.listOf lib.types.package;
    default = [ ];
    internal = true;
    description = ''
      Derivations whose failure fails the image directory's and the installer's builds: the
      rules, grants and kernel modules checks, and the tests with `chalkos.testsOnBuild`. Unlike
      `system.checks`, they stay out of the system, so a changed check changes neither the
      image's content nor its root hash.
    '';
  };

  options.chalkos.imageDirectory.annotations = lib.mkOption {
    type = lib.types.attrsOf lib.types.str;
    default = { };
    example = {
      "org.opencontainers.image.source" = "https://github.com/example/cluster";
    };
    description = ''
      Annotations of the image's OCI manifest by key, which `metadata.json` records and
      `chalkbuild oci` writes into the manifest. The image sets
      `org.opencontainers.image.revision` and `org.opencontainers.image.version` from mkImage's
      [`revision`](mkimages.md#revision) and [`tag`](mkimages.md#tag) when it is given them, and
      a flavor adds its own, such as the Kubernetes flavor's `dev.chalkos.kubernetes.version`.
      Like the revision and tag, they change no root hash.
    '';
  };

  options.chalkos.provenance = {
    revision = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = ''
        The git revision `metadata.json` records; mkImage sets it from its
        [`revision`](mkimages.md#revision) argument.
      '';
    };
    tag = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = ''
        The git tag `metadata.json` records; mkImage sets it from its [`tag`](mkimages.md#tag)
        argument.
      '';
    };
  };

  # A flavor's name is a file name in facts/ and the name chalkctl and chalkd look its facts up by.
  config.assertions = map (flavor: {
    assertion = builtins.match "[a-z0-9-]+" flavor != null;
    message = "chalkos.imageDirectory.facts names the flavor \"${flavor}\"; a flavor's name is lower-case letters, digits and dashes";
  }) (lib.attrNames config.chalkos.imageDirectory.facts);

  config.chalkos.imageDirectory.annotations =
    lib.optionalAttrs (provenance.revision != null) {
      "org.opencontainers.image.revision" = provenance.revision;
    }
    // lib.optionalAttrs (provenance.tag != null) {
      "org.opencontainers.image.version" = provenance.tag;
    };

  config.system.build = {
    chalkosImageFits = fits;
    chalkosMetadata = metadata;
    chalkosImage =
      let
        image = config.system.build.image;
        raw = config.image.fileName;
      in
      pkgs.runCommand "${config.image.repart.name}-image"
        {
          inherit fits;
          inherit (config.chalkos.imageDirectory) checks;
          nativeBuildInputs = [
            pkgs.jq
            pkgs.chalkos.relabel-partitions
          ];
        }
        ''
          mkdir $out
          # Slot A's labels name its store by the root hash's first 16 hex digits, which only the
          # built image knows: the raw image is copied, keeping its holes, and its slot relabelled
          # by the partition UUIDs repart reported, which repart-output.json names as well.
          id=$(jq -r '[.[] | .roothash // empty] | first | .[0:16]' ${image}/repart-output.json)
          cp --sparse=always ${image}/${raw} $out/${raw}
          chmod u+w $out/${raw}
          jq -r --arg id "$id" '.[] | select(.roothash != null)
            | [(.uuid | ascii_downcase), (if (.type | endswith("-verity")) then "store-verity_" else "store_" end) + $id]
            | @tsv' ${image}/repart-output.json | chalkos-relabel-partitions $out/${raw} uuid
          jq --arg id "$id" 'map(
              if .roothash == null then .
              elif (.type | endswith("-verity")) then .label = "store-verity_" + $id
              else .label = "store_" + $id end)' \
            ${image}/repart-output.json > $out/repart-output.json
          ln -s ${config.environment.etc."chalkos/repart.d".source} $out/repart.d
          ln -s ${config.system.build.chalkosSchemas} $out/schemas
          ln -s ${facts} $out/facts
          cp ${metadata} $out/metadata.json
          ${lib.concatStrings (
            lib.mapAttrsToList (name: path: ''
              ln -s ${path} $out/${name}
            '') config.chalkos.imageDirectory.contractFiles
          )}
        '';
  };
}
