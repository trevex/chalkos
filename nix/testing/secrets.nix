# Test-only secrets of the cluster test in the format of `chalkctl gen secrets --cluster test
# --plaintext`, from test/fixtures/secrets, with the test Bootstrap CA, so every build of them, and
# of the test images that carry the cluster's CA and that Bootstrap CA, is the same. Never use them
# outside chalklab tests: the keys are public.
{ pkgs }:
pkgs.runCommand "chalkos-test-secrets"
  {
    nativeBuildInputs = [ pkgs.jq ];
    secrets = ../../test/fixtures/secrets/test.json;
    bootstrapCA = ../../test/fixtures/secrets/bootstrap-ca.pem;
    bootstrapCAKey = ../../test/fixtures/secrets/bootstrap-ca.key;
  }
  ''
    mkdir -p $out
    cp $secrets $out/test.json
    # The public half, as chalkctl writes it: the cluster CA's and the node issuer's
    # certificates, current first.
    jq '{version, cluster, ca: ([.ca.current.certificate] + [(.ca.accepted // [])[].certificate]),
      nodeIssuer: ([.nodeIssuer.current.certificate] + [(.nodeIssuer.accepted // [])[].certificate])}' \
      $secrets > $out/test.pub.json
    # The Bootstrap CAs the test images carry: the cluster CA, so the admin certificate of the
    # secrets installs them, and a Bootstrap CA of its own, whose certificate and key are
    # test-bootstrap-ca.pem and .key, so a test installs with a bootstrap client of it.
    jq -j .ca.current.certificate $secrets > $out/bootstrap-ca.pem
    cat $bootstrapCA >> $out/bootstrap-ca.pem
    cp $bootstrapCA $out/test-bootstrap-ca.pem
    cp $bootstrapCAKey $out/test-bootstrap-ca.key
  ''
