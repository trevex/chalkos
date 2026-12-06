# chalkos-orchestration-test DIR OUT runs the orchestration test of DIR, which holds
# orchestration.json, hooks.json, secrets.json, script.json and expect.golden, writes the trail to
# OUT and fails when it differs from expect.golden. It is the test binary of
# pkg/sdk/engine/orchestrationtest, whose run goes in a synctest bubble, which needs a *testing.T.
# chalkos.tests' orchestration tests run it at build time alone, so no image carries it.
{ buildGoProgram, runtimeShell }:
buildGoProgram {
  pname = "chalkos-orchestration-test";
  paths = [
    ../../pkg/api/check/v1
    ../../pkg/api/check/v1/checkv1connect
    ../../pkg/api/hook/v1
    ../../pkg/api/hook/v1/hookv1connect
    ../../pkg/api/node/v1
    ../../pkg/api/node/v1/nodev1connect
    ../../pkg/arch
    ../../pkg/atomicfile
    ../../pkg/chalkd
    ../../pkg/chalkd/flavor
    ../../pkg/chalkd/renewal
    ../../pkg/chalkd/rpc
    ../../pkg/check
    ../../pkg/cli
    ../../pkg/client
    ../../pkg/clustersecrets
    ../../pkg/command
    ../../pkg/config
    ../../pkg/config/slot
    ../../pkg/constants
    ../../pkg/contract
    ../../pkg/diagnostics
    ../../pkg/dns
    ../../pkg/effects
    ../../pkg/esp
    ../../pkg/facts
    ../../pkg/fatfs
    ../../pkg/fencefile
    ../../pkg/flavor
    ../../pkg/golden
    ../../pkg/hook
    ../../pkg/hook/display
    ../../pkg/hook/runner
    ../../pkg/identity
    ../../pkg/image
    ../../pkg/imagecheck
    ../../pkg/imagepart
    ../../pkg/imageref
    ../../pkg/install
    ../../pkg/jsonfile
    ../../pkg/materials
    ../../pkg/modulepolicy
    ../../pkg/networkdschema
    ../../pkg/nodeconfig
    ../../pkg/nodetrust
    ../../pkg/ociimage
    ../../pkg/orchestration
    ../../pkg/outputs
    ../../pkg/pki
    ../../pkg/poll
    ../../pkg/reason
    ../../pkg/refusals
    ../../pkg/rules
    ../../pkg/schema
    ../../pkg/schema/schematest
    ../../pkg/sdk
    ../../pkg/sdk/bringup
    ../../pkg/sdk/engine
    ../../pkg/sdk/engine/orchestrationtest
    ../../pkg/sdk/flavor
    ../../pkg/sdk/hookcall
    ../../pkg/sdk/materials
    ../../pkg/sdk/phase
    ../../pkg/sdk/rotation
    ../../pkg/sdk/rotation/rotationtest
    ../../pkg/sdk/sdktest
    ../../pkg/sdk/sim
    ../../pkg/sdk/simnode
    ../../pkg/sdk/simrand
    ../../pkg/secureboot
    ../../pkg/statusview
    ../../pkg/storage
    ../../pkg/storage/gpt
    ../../pkg/storage/hostops
    ../../pkg/storage/node
    ../../pkg/storeslot
    ../../pkg/strs
    ../../pkg/tool
    ../../pkg/tool/systemctl
    ../../pkg/trustlists
    ../../pkg/uki
    ../../pkg/upgrade
    ../../pkg/verity
    ../../pkg/version
  ];
  withTests = true;
  subPackages = [ "pkg/sdk/engine/orchestrationtest" ];
  buildPhase = ''
    runHook preBuild
    go test -c -o chalkos-orchestration-test.test ./pkg/sdk/engine/orchestrationtest
    runHook postBuild
  '';
  installPhase = ''
    runHook preInstall
    install -Dm755 chalkos-orchestration-test.test $out/libexec/chalkos-orchestration-test.test
    mkdir -p $out/bin
    cat > $out/bin/chalkos-orchestration-test <<EOF
    #!${runtimeShell}
    CHALKOS_ORCHESTRATION_TEST=\$1 CHALKOS_ORCHESTRATION_OUT=\$2 exec $out/libexec/chalkos-orchestration-test.test -test.run '^TestScript\$'
    EOF
    chmod +x $out/bin/chalkos-orchestration-test
    runHook postInstall
  '';
  # go-lint compares paths with what the test binary imports.
  passthru.goTest = true;
}
