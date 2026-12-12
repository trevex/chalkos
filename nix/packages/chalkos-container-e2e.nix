# chalkos-container-e2e, the container test as one program, which the app container-test runs.
{ buildGoProgram, treeGoPaths }:
buildGoProgram {
  pname = "chalkos-container-e2e";
  paths = treeGoPaths;
  withTests = true;
  subPackages = null;
  buildPhase = ''
    runHook preBuild
    go test -c -o chalkos-container-e2e ./test/container
    runHook postBuild
  '';
  installPhase = ''
    runHook preInstall
    install -Dm755 chalkos-container-e2e $out/bin/chalkos-container-e2e
    runHook postInstall
  '';
}
