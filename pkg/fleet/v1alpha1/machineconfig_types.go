package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// MachineConfigSpec is a MachineConfig's spec.
type MachineConfigSpec struct {
	// Documents are config documents as multi-document YAML, the same documents chalkctl reads
	// from files. Secret values never go here: Secret documents name their sources.
	// +kubebuilder:validation:MinLength=1
	Documents string `json:"documents"`
}

// MachineConfig holds config documents that a Fleet, Cluster, MachinePool or Machine names in its
// files.
//
// +kubebuilder:object:root=true
// +kubebuilder:resource:categories=chalkos
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type MachineConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec MachineConfigSpec `json:"spec"`
}

// MachineConfigList is a list of MachineConfigs.
//
// +kubebuilder:object:root=true
type MachineConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []MachineConfig `json:"items"`
}
