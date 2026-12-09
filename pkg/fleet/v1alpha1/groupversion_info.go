// Package v1alpha1 holds the fleet.chalkos.dev/v1alpha1 kinds the chalkos controller serves:
// Cluster, MachinePool, Machine, MachineConfig, Operation and Endpoint. Their specs carry the
// fields of the cluster documents chalkctl reads, with the same names, plus the fields only the
// controller reads. Where chalkctl takes a file path, the controller takes a MachineConfig.
// Package github.com/chalkos-dev/chalkos/pkg/fleet/kube builds one cluster from these objects.
//
// +kubebuilder:object:generate=true
// +groupName=fleet.chalkos.dev
package v1alpha1

// The deepcopy methods in zz_generated.deepcopy.go are generated here, by nix run .#generate. The
// CRDs and the API reference are generated from this package in the chalkos controller's
// repository, which serves the kinds.

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion is the group and version of the kinds.
	GroupVersion = schema.GroupVersion{Group: "fleet.chalkos.dev", Version: "v1alpha1"}

	// SchemeBuilder registers the kinds with a scheme.
	SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

	// AddToScheme adds the kinds to a scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)

// addKnownTypes adds the kinds and their lists to s.
func addKnownTypes(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion,
		&Cluster{}, &ClusterList{},
		&MachinePool{}, &MachinePoolList{},
		&Machine{}, &MachineList{},
		&MachineConfig{}, &MachineConfigList{},
		&Operation{}, &OperationList{},
		&Endpoint{}, &EndpointList{},
	)
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
}
