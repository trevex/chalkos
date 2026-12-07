# chalkos-generate writes the Go code controller-gen makes from the Kubernetes API types: the
# deepcopy methods of pkg/fleet/v1alpha1 (zz_generated.deepcopy.go). The CRDs and the API
# reference of those types are generated in the chalkos controller's repository, which serves them.
# nix run .#generate runs it in the repository's root, and the check deepcopy-generated runs it on
# the source and fails when the tracked file differs.
{
  writeShellApplication,
  go,
  kubernetes-controller-tools,
}:
writeShellApplication {
  name = "chalkos-generate";
  runtimeInputs = [
    go
    kubernetes-controller-tools
  ];
  text = ''
    if [ ! -f go.mod ] || [ ! -d pkg/fleet/v1alpha1 ]; then
      echo "chalkos-generate: run it in the repository's root" >&2
      exit 1
    fi
    controller-gen object paths=./pkg/fleet/v1alpha1/...
  '';
}
