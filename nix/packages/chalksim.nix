# chalksim, the flavor test kit's simulator: chalksim run|explore|check [FLAGS] SCENARIO|DIR... It
# is the test binary of pkg/sdk/sim/cmd, whose simulations run in synctest bubbles, which need a
# *testing.T, behind a wrapper that passes the command and its arguments after --; --update
# rewrites golden files and -v shows each scenario. chalkos.tests' simulation tests run it at
# build time, and system.build.chalksim presets an image's bundle; no image carries it.
{ buildGoProgram, runtimeShell }:
buildGoProgram {
  pname = "chalksim";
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
    ../../pkg/chalkd/renewal
    ../../pkg/chalkd/rpc
    ../../pkg/check
    ../../pkg/cli
    ../../pkg/client
    ../../pkg/agefile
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
    ../../pkg/fencefile
    ../../pkg/flavor
    ../../pkg/fleet
    ../../pkg/golden
    ../../pkg/hook
    ../../pkg/hook/runner
    ../../pkg/identity
    ../../pkg/image
    ../../pkg/imagecheck
    ../../pkg/imagepart
    ../../pkg/imageref
    ../../pkg/install
    ../../pkg/installstate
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
    ../../pkg/platform
    ../../pkg/poll
    ../../pkg/reason
    ../../pkg/repartdef
    ../../pkg/refusals
    ../../pkg/rules
    ../../pkg/schema
    ../../pkg/sdk
    ../../pkg/sdk/engine
    ../../pkg/sdk/flavor
    ../../pkg/sdk/sim
    ../../pkg/sdk/sim/cmd
    ../../pkg/sdk/simnode
    ../../pkg/sdk/simrand
    ../../pkg/secureboot
    ../../pkg/statusview
    ../../pkg/storage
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
  subPackages = [ "pkg/sdk/sim/cmd" ];
  buildPhase = ''
    runHook preBuild
    go test -c -o chalksim.test ./pkg/sdk/sim/cmd
    runHook postBuild
  '';
  installPhase = ''
    runHook preInstall
    install -Dm755 chalksim.test $out/libexec/chalksim.test
    mkdir -p $out/bin
    cat > $out/bin/chalksim <<'EOF'
    #!${runtimeShell}
    if [ $# -eq 0 ]; then
      echo "usage: chalksim run|explore|check [--bundle DIR] [--model FILE] [--goldens DIR] [--seeds A-B] [--update] [-v] SCENARIO|DIR..." >&2
      exit 2
    fi
    cmd=$1
    shift
    test=()
    args=()
    for a in "$@"; do
      case $a in
        --update) test+=(-update) ;;
        -v | --verbose) test+=(-test.v) ;;
        *) args+=("$a") ;;
      esac
    done
    exec @out@/libexec/chalksim.test -test.run '^TestChalksim$' "''${test[@]}" -- "$cmd" "''${args[@]}"
    EOF
    substituteInPlace $out/bin/chalksim --replace-fail @out@ $out
    chmod +x $out/bin/chalksim
    runHook postInstall
  '';
  # go-lint compares paths with what the test binary imports.
  passthru.goTest = true;
}
