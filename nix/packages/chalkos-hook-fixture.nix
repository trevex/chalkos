# The fixture hook program of test/fixtures/hooks, a hook program of the upgrade image TestUpgrade
# calls through chalkd.
{ buildGoProgram }:
buildGoProgram {
  pname = "chalkos-hook-fixture";
  paths = [
    ../../test/fixtures/hooks
    ../../test/fixtures/agent/sock
    ../../pkg/hook
    ../../pkg/api
  ];
  subPackages = [ "test/fixtures/hooks" ];
  postInstall = ''
    mv $out/bin/hooks $out/bin/chalkos-hook-fixture
  '';
}
