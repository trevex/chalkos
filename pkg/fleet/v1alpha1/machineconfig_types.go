package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// MachineConfigSpec is a MachineConfig's spec.
// +kubebuilder:validation:XValidation:rule="has(self.documents) && size(self.documents) > 0",message="documents holds one config document at least",fieldPath=".documents"
type MachineConfigSpec struct {
	// Documents are config documents. Secret documents name their values as kubernetes://
	// sources here; chalkctl also reads inline values and local sources. A MachineConfig
	// needs one document at least: the API server refuses an omitted or empty list.
	// +listType=atomic
	// +optional
	Documents []ConfigDocument `json:"documents,omitempty"`
}

// MachineConfig holds config documents that a Cluster, MachinePool or Machine names in its
// configs.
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
