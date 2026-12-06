# chalkos-orchestration-test DIR OUT runs the orchestration test of DIR, which holds
# orchestration.json, hooks.json, script.json and expect.golden, writes the trail to OUT and fails
# when it differs from expect.golden. It is the test binary of pkg/sdk/engine/orchestrationtest,
# whose run goes in a synctest bubble, which needs a *testing.T. chalkos.tests' orchestration
# tests run it at build time alone, so no image carries it.
{ buildGoProgram, runtimeShell }:
buildGoProgram {
  pname = "chalkos-orchestration-test";
  paths = [
    ../../pkg/api/hook/v1
    ../../pkg/api/hook/v1/hookv1connect
    ../../pkg/api/node/v1
    ../../pkg/api/node/v1/nodev1connect
    ../../pkg/arch
    ../../pkg/atomicfile
    ../../pkg/check
    ../../pkg/client
    ../../pkg/clustersecrets
    ../../pkg/command
    ../../pkg/config
    ../../pkg/constants
    ../../pkg/contract
    ../../pkg/diagnostics
    ../../pkg/dns
    ../../pkg/effects
    ../../pkg/esp
    ../../pkg/facts
    ../../pkg/fatfs
    ../../pkg/hook
    ../../pkg/hook/runner
    ../../pkg/identity
    ../../pkg/image
    ../../pkg/imagepart
    ../../pkg/imageref
    ../../pkg/jsonfile
    ../../pkg/materials
    ../../pkg/networkdschema
    ../../pkg/ociimage
    ../../pkg/orchestration
    ../../pkg/outputs
    ../../pkg/pki
    ../../pkg/poll
    ../../pkg/reason
    ../../pkg/refusals
    ../../pkg/rules
    ../../pkg/schema
    ../../pkg/sdk
    ../../pkg/sdk/engine
    ../../pkg/sdk/engine/orchestrationtest
    ../../pkg/sdk/flavor
    ../../pkg/sdk/materials
    ../../pkg/sdk/sim
    ../../pkg/sdk/simnode
    ../../pkg/sdk/simrand
    ../../pkg/statusview
    ../../pkg/storage
    ../../pkg/strs
    ../../pkg/tool
    ../../pkg/tool/systemctl
    ../../pkg/trustlists
    ../../pkg/uki
    ../../pkg/verity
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
