# chalktest-agent of test/fixtures/agent, the service of the test images' chalktest flavor.
{ buildGoProgram }:
buildGoProgram {
  pname = "chalktest-agent";
  paths = [
    ../../test/fixtures/agent
    ../../pkg/atomicfile
    ../../pkg/nodetrust
    ../../pkg/pki
    ../../pkg/trustlists
  ];
  subPackages = [ "test/fixtures/agent" ];
  postInstall = ''
    mv $out/bin/agent $out/bin/chalktest-agent
  '';
}
