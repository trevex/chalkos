# Test-only secrets of the cluster test in the format of `chalkctl gen secrets --cluster test
# --plaintext`, from test/fixtures/secrets, so every build of them, and of the test images that
# carry the cluster's CA as their bootstrap CA, is the same. Never use them outside chalklab
# tests: the keys are public.
{ pkgs }:
pkgs.runCommand "chalkos-test-secrets"
  {
    nativeBuildInputs = [ pkgs.jq ];
    secrets = ../../test/fixtures/secrets/test.json;
  }
  ''
    mkdir -p $out
    cp $secrets $out/test.json
    # The public half, as chalkctl writes it: the cluster CA's and the node issuer's
    # certificates, current first.
    jq '{version, cluster, ca: ([.ca.current.certificate] + [(.ca.accepted // [])[].certificate]),
      nodeIssuer: ([.nodeIssuer.current.certificate] + [(.nodeIssuer.accepted // [])[].certificate])}' \
      $secrets > $out/test.pub.json
    # The cluster CA, which the test images carry as their bootstrap CA, so the admin
    # certificate of the secrets installs them.
    jq -j .ca.current.certificate $secrets > $out/bootstrap-ca.pem
  ''
