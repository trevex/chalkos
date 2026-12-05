#!/usr/bin/env bash
# Writes the test-only secrets of this directory anew: secrets.json, a version 4 secrets file as
# `chalkctl gen secrets --plaintext` and `chalkctl secrets sync` write it for the fixtures' fleet
# documents, and the Secure Boot keys PK, KEK and db with their certificates. Run it from the
# development shell, which has openssl and jq, to rotate them; the test images and VMs then change
# with them. Every certificate is valid from 2026-01-01 to
# 2126-01-01, so no VM clock sees it outside its validity.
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

# The common names of the Kubernetes CAs, as the Kubernetes images declare them.
declare -A cn=([ca]=kubernetes [front-proxy]=front-proxy-ca [etcd]=etcd-ca [kubelet-serving]=kubelet-serving-ca)
# kubernetes <cluster>: the cluster's four CAs, service account key and encryption key.
kubernetes() {
  for name in ca front-proxy etcd kubelet-serving; do
    ca "$1-$name" "${cn[$name]}" 0
  done
  key "$1-sa.key"
  openssl rand -base64 32 >"$work/$1-encryption"
}
# The Kubernetes clusters of the fixtures' fleet documents.
k8s=(lab bgp ha)
for c in "${k8s[@]}"; do kubernetes "$c"; done
clusters=(test routers "${k8s[@]}")
for c in "${clusters[@]}"; do node_ca "$c"; done

# Version 4: core material top-level, and a part for each cluster of the fixtures' fleet documents
# (test, of the test images' flavor chalktest; routers, of the router flavor; lab, bgp and ha, of
# the Kubernetes flavor), each with its node CA, and a Kubernetes cluster's materials.
jq -n \
  --rawfile caCert "$work/ca.crt" --rawfile caKey "$work/ca.key" \
  --argjson nodeCAs "$(for c in "${clusters[@]}"; do
    jq -n --arg c "$c" --rawfile cert "$work/$c-node-ca.crt" --rawfile key "$work/$c-node-ca.key" \
      '{($c): {type: "x509-ca", current: {certificate: $cert, key: $key}}}'
  done | jq -s add)" \
  --arg recovery "$(openssl rand -base64 32)" \
  --argjson k8s "$(for c in "${k8s[@]}"; do
    jq -n --arg c "$c" \
      --rawfile ca "$work/$c-ca.crt" --rawfile caKey "$work/$c-ca.key" \
      --rawfile fp "$work/$c-front-proxy.crt" --rawfile fpKey "$work/$c-front-proxy.key" \
      --rawfile etcd "$work/$c-etcd.crt" --rawfile etcdKey "$work/$c-etcd.key" \
      --rawfile ks "$work/$c-kubelet-serving.crt" --rawfile ksKey "$work/$c-kubelet-serving.key" \
      --rawfile sa "$work/$c-sa.key" --rawfile enc "$work/$c-encryption" \
      '{($c): {
        ca: {type: "x509-ca", current: {certificate: $ca, key: $caKey}},
        frontProxyCA: {type: "x509-ca", current: {certificate: $fp, key: $fpKey}},
        etcdCA: {type: "x509-ca", current: {certificate: $etcd, key: $etcdKey}},
        kubeletServingCA: {type: "x509-ca", current: {certificate: $ks, key: $ksKey}},
        serviceAccountKey: {type: "signing-key", current: {key: $sa}},
        encryptionKey: {type: "named-symmetric-key", current: {name: "chalkos-20260101t000000z", key: ($enc | rtrimstr("\n"))}}}}'
  done | jq -s add)" \
  '{version: 4, storeVersion: 1,
    osCA: {certificate: $caCert, key: $caKey}, recoverySecret: $recovery,
    clusters: ({test: {flavor: "chalktest"}, routers: {flavor: "router"}}
      + ($k8s | map_values({flavor: "kubernetes", materials: .})))
      | with_entries(.value += {nodeCA: $nodeCAs[.key]})}' \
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
