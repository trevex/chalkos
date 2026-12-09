#!/usr/bin/env bash
# Writes the test-only secrets of this directory anew: test.json, a version 5 secrets file as
# `chalkctl gen secrets --cluster test --plaintext` and `chalkctl secrets sync` write it for the
# fixtures' documents, the test Bootstrap CA, and the Secure Boot keys PK, KEK and db with their
# certificates. Run it from the development shell, which has openssl and jq, to rotate them; the
# test images and VMs then change with them. Every certificate is valid from 2026-01-01 to 2126-01-01, so no VM clock sees it
# outside its validity.
set -euo pipefail
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

validity=(-not_before 20260101000000Z -not_after 21260101000000Z)
key() { openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$work/$1"; }
# ca <name> <common name> <path length>
ca() {
  key "$1.key"
  openssl req -x509 -new -key "$work/$1.key" -sha256 "${validity[@]}" -subj "/CN=$2" \
    -addext "basicConstraints=critical,CA:TRUE,pathlen:$3" \
    -addext "keyUsage=critical,keyCertSign,cRLSign" -out "$work/$1.crt"
}

# lists <cluster CA key>: adds trustGeneration, revocations and retired to test.json.
lists() {
  local rev='{"version":1,"entries":[]}' ret='{"version":1,"names":[]}'
  sig() { printf '%s' "$1" | openssl dgst -sha256 -sign "$2" -binary | base64 -w0; }
  jq --arg rev "$(printf '%s' "$rev" | base64 -w0)" --arg revSig "$(sig "$rev" "$1")" \
    --arg ret "$(printf '%s' "$ret" | base64 -w0)" --arg retSig "$(sig "$ret" "$1")" \
    '.trustGeneration = 1
      | .revocations = {version: 1, list: $rev, signature: $revSig}
      | .retired = {version: 1, list: $ret, signature: $retSig}' \
    test.json >"$work/test.json"
  mv "$work/test.json" test.json
}

# The cluster CA of the fixtures' cluster test issues its node issuer, which issues the
# certificates of the cluster's nodes for TLS servers and clients only. Subjects name the cluster
# and the month, as chalkctl's do.
ca ca "chalkos cluster CA test 2026-01" 2
printf '%s\n' "basicConstraints=critical,CA:TRUE,pathlen:0" "keyUsage=critical,keyCertSign,cRLSign" \
  "extendedKeyUsage=serverAuth,clientAuth" "subjectKeyIdentifier=hash" "authorityKeyIdentifier=keyid" \
  >"$work/node-issuer.ext"
key node-issuer.key
openssl req -new -key "$work/node-issuer.key" -subj "/CN=chalkos node issuer test 2026-01" -out "$work/node-issuer.csr"
openssl x509 -req -in "$work/node-issuer.csr" -CA "$work/ca.crt" -CAkey "$work/ca.key" -set_serial 2 \
  -sha256 "${validity[@]}" -extfile "$work/node-issuer.ext" -out "$work/node-issuer.crt"

# Version 5: the cluster test, of the test images' flavor chalktest, with its cluster CA, its node
# issuer and the flavor's material chalktestToken, random, 32 bytes.
jq -n \
  --rawfile caCert "$work/ca.crt" --rawfile caKey "$work/ca.key" \
  --rawfile niCert "$work/node-issuer.crt" --rawfile niKey "$work/node-issuer.key" \
  --arg recovery "$(openssl rand -base64 32)" --arg token "$(openssl rand -base64 32)" \
  '{version: 5, cluster: "test", flavor: "chalktest", storeVersion: 1,
    ca: {type: "x509-ca", current: {certificate: $caCert, key: $caKey}},
    nodeIssuer: {type: "x509-ca", current: {certificate: $niCert, key: $niKey}},
    recoverySecret: $recovery,
    materials: {chalktestToken: {type: "random", current: {value: $token}}}}' \
  >test.json

# Trust generation 1 and the two lists, empty at version 1, each signed with the cluster CA key
# over the list's exact bytes (ECDSA with SHA-256, DER), as chalkctl gen secrets writes them.
lists "$work/ca.key"

# A Bootstrap CA of its own, which the test images carry beside the cluster CA, as
# chalkbuild bootstrap-ca new makes one; its key stays unencrypted here, as the test keys are
# public anyway. A test issues its bootstrap clients.
key bootstrap-ca.key
openssl req -x509 -new -key "$work/bootstrap-ca.key" -sha256 "${validity[@]}" -subj "/CN=chalkos test bootstrap 2026" \
  -addext "basicConstraints=critical,CA:TRUE,pathlen:0" -addext "keyUsage=critical,keyCertSign,cRLSign" \
  -out bootstrap-ca.pem
cp "$work/bootstrap-ca.key" bootstrap-ca.key

# The Secure Boot keys, RSA 2048 as firmware takes them.
mkdir -p secureboot
for k in PK KEK db; do
  openssl req -new -x509 -newkey rsa:2048 -nodes -sha256 "${validity[@]}" \
    -subj "/CN=chalkos test $k/" -keyout "secureboot/$k.key" -out "secureboot/$k.crt"
done
chmod 644 secureboot/*.key
