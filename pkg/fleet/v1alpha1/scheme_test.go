package v1alpha1_test

import (
	"testing"

	"k8s.io/apimachinery/pkg/runtime"

	"github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
)

// TestAddToScheme registers every kind and its list under fleet.chalkos.dev/v1alpha1.
func TestAddToScheme(t *testing.T) {
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	for _, obj := range []runtime.Object{
		&v1alpha1.Cluster{}, &v1alpha1.ClusterList{},
		&v1alpha1.MachinePool{}, &v1alpha1.MachinePoolList{},
		&v1alpha1.Machine{}, &v1alpha1.MachineList{},
		&v1alpha1.MachineConfig{}, &v1alpha1.MachineConfigList{},
		&v1alpha1.Operation{}, &v1alpha1.OperationList{},
		&v1alpha1.Endpoint{}, &v1alpha1.EndpointList{},
	} {
		gvks, _, err := s.ObjectKinds(obj)
		if err != nil || len(gvks) != 1 || gvks[0].GroupVersion() != v1alpha1.GroupVersion {
			t.Errorf("ObjectKinds(%T) = %v, %v", obj, gvks, err)
		}
	}
	if s.Recognizes(v1alpha1.GroupVersion.WithKind("Fleet")) {
		t.Error("the scheme still knows Fleet")
	}
}
