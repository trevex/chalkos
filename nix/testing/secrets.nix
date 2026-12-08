# Test-only cluster secrets in the format of `chalkctl gen secrets --plaintext`, from the files of
# test/fixtures/secrets, so every build of them, and of the test images that carry their OS CA as
# their bootstrap CA, is the same. Never use them outside chalklab tests: the keys are public.
{ pkgs }:
pkgs.runCommand "chalkos-test-secrets"
  {
    nativeBuildInputs = [ pkgs.jq ];
    secrets = ../../test/fixtures/secrets/secrets.json;
  }
  ''
    mkdir -p $out
    cp $secrets $out/secrets.json
    # The public half, as chalkctl writes it: the OS CA, and each cluster's node CA and the
    # certificates of its x509-ca materials.
    jq '{version, osCA: {certificate: .osCA.certificate},
      clusters: (.clusters | map_values({nodeCA: .nodeCA.current.certificate,
        materials: ((.materials // {}) | map_values(select(.type == "x509-ca") | .current.certificate))}))}' \
      $secrets > $out/secrets.pub.json
    # The OS CA, which the test images carry as their bootstrap CA.
    jq -j .osCA.certificate $secrets > $out/bootstrap-ca.pem
  ''
