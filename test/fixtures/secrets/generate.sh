#!/usr/bin/env bash
# Writes the test-only secrets of this directory anew: secrets.json, a version 4 secrets file as
# `chalkctl gen secrets --plaintext` and `chalkctl secrets sync` write it for the fixtures' fleet
# documents, and the Secure Boot keys PK, KEK and db with their certificates. Run it from the
# development shell, which has openssl and jq, to rotate them; the test images and VMs then change
# with them. Every certificate is valid from 2026-01-01 to 2126-01-01, so no VM clock sees it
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

# lists <OS CA key>: adds trustGeneration, revocations and retired to secrets.json.
lists() {
  local rev='{"version":1,"entries":[]}' ret='{"version":1,"names":[]}'
  sig() { printf '%s' "$1" | openssl dgst -sha256 -sign "$2" -binary | base64 -w0; }
  jq --arg rev "$(printf '%s' "$rev" | base64 -w0)" --arg revSig "$(sig "$rev" "$1")" \
    --arg ret "$(printf '%s' "$ret" | base64 -w0)" --arg retSig "$(sig "$ret" "$1")" \
    '.trustGeneration = 1
      | .revocations = {version: 1, list: $rev, signature: $revSig}
      | .retired = {version: 1, list: $ret, signature: $retSig}' \
    secrets.json >"$work/secrets.json"
  mv "$work/secrets.json" secrets.json
}

# The OS CA issues each cluster's node CA, which issues the certificates of the cluster's nodes for
# TLS servers and clients only. Its subject names the cluster and the month, as chalkctl's do.
ca ca "chalkos OS CA" 1
printf '%s\n' "basicConstraints=critical,CA:TRUE,pathlen:0" "keyUsage=critical,keyCertSign,cRLSign" \
  "extendedKeyUsage=serverAuth,clientAuth" "subjectKeyIdentifier=hash" "authorityKeyIdentifier=keyid" \
  >"$work/node-ca.ext"
serial=2
# node_ca <cluster>
node_ca() {
  key "$1-node-ca.key"
  openssl req -new -key "$work/$1-node-ca.key" -subj "/CN=chalkos node CA $1 2026-01" -out "$work/$1-node-ca.csr"
  openssl x509 -req -in "$work/$1-node-ca.csr" -CA "$work/ca.crt" -CAkey "$work/ca.key" -set_serial "$serial" \
    -sha256 "${validity[@]}" -extfile "$work/node-ca.ext" -out "$work/$1-node-ca.crt"
  serial=$((serial + 1))
}

# The cluster of the fixtures' fleet documents, of the test images' flavor chalktest.
clusters=(test)
for c in "${clusters[@]}"; do node_ca "$c"; done

# Version 4: core material top-level, and a part for the cluster of the fixtures' fleet documents,
# with its node CA and the chalktest flavor's material chalktestToken, random, 32 bytes.
jq -n \
  --rawfile caCert "$work/ca.crt" --rawfile caKey "$work/ca.key" \
  --argjson nodeCAs "$(for c in "${clusters[@]}"; do
    jq -n --arg c "$c" --rawfile cert "$work/$c-node-ca.crt" --rawfile key "$work/$c-node-ca.key" \
      '{($c): {type: "x509-ca", current: {certificate: $cert, key: $key}}}'
  done | jq -s add)" \
  --arg recovery "$(openssl rand -base64 32)" --arg token "$(openssl rand -base64 32)" \
  '{version: 4, storeVersion: 1,
    osCA: {certificate: $caCert, key: $caKey}, recoverySecret: $recovery,
    clusters: ({test: {flavor: "chalktest"}}
      | with_entries(.value += {nodeCA: $nodeCAs[.key]})
      | .test.materials = {chalktestToken: {type: "random", current: {value: $token}}})}' \
  >secrets.json

# Trust generation 1 and the two lists, empty at version 1, each signed with the OS CA key over
# the list's exact bytes (ECDSA with SHA-256, DER), as chalkctl gen secrets writes them.
lists "$work/ca.key"

# The Secure Boot keys, RSA 2048 as firmware takes them.
mkdir -p secureboot
for k in PK KEK db; do
  openssl req -new -x509 -newkey rsa:2048 -nodes -sha256 "${validity[@]}" \
    -subj "/CN=chalkos test $k/" -keyout "secureboot/$k.key" -out "secureboot/$k.crt"
done
chmod 644 secureboot/*.key
