package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// MachinePoolSpec is a MachinePool's spec.
type MachinePoolSpec struct {
	// ClusterRef names the cluster the pool's machines belong to. It is immutable, as the
	// clusterRef of the pool's Machines is.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="clusterRef is immutable"
	ClusterRef LocalRef `json:"clusterRef"`
	// ImageName is the image the pool's machines run, of its Cluster's images.
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`
	ImageName string `json:"imageName"`
	// Configs are MachineConfigs every machine of the pool gets, after its cluster's and before
	// its own.
	// +optional
	Configs []ConfigRef `json:"configs,omitempty"`
	// Files are config files every machine of the pool gets after Configs: paths and globs
	// relative to the file that declares the pool. chalkctl reads them; the API server refuses
	// them, and chalkctl cluster import turns each into a MachineConfig.
	// +kubebuilder:validation:XValidation:rule="false",message="files is resolved by chalkctl; use chalkctl cluster import"
	// +optional
	Files []string `json:"files,omitempty"`
	// Rollout are defaults of runs over the pool's machines, which narrow the cluster's.
	// +optional
	Rollout *Rollout `json:"rollout,omitempty"`
	// NodeTemplate are config documents rendered for each machine of the pool. A string that is
	// exactly ${expr} becomes the value of the CEL expression expr; ${expr} inside text becomes
	// its value as text. Expressions read machine: metadata.name, spec.poolRef.name,
	// spec.address, spec.facts and spec.locked.
	// +optional
	NodeTemplate []ConfigDocument `json:"nodeTemplate,omitempty"`
	// Machines are machines of the pool by name, listed inline. The controller creates a Machine
	// for each, owned by the pool, and keeps it in line with its entry: a change goes into the
	// pool, not the Machine.
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.matches('^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$'))",message="machine names are lower-case letters, digits, '-' and '.'"
	// +optional
	Machines map[string]MachineSettings `json:"machines,omitempty"`
}

// MachinePoolStatus is a MachinePool's status.
type MachinePoolStatus struct {
	// ObservedGeneration is the generation of the spec the status describes.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Conditions are the pool's conditions.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// MachinePool is what a part of a cluster shares: the image its machines run, the config they
// get, defaults for runs and documents rendered per machine. It creates no machines of its own.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories=chalkos
// +kubebuilder:printcolumn:name="Cluster",type=string,JSONPath=`.spec.clusterRef.name`
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=`.spec.imageName`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type MachinePool struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec   MachinePoolSpec   `json:"spec"`
	Status MachinePoolStatus `json:"status,omitempty"`
}

// MachinePoolList is a list of MachinePools.
//
// +kubebuilder:object:root=true
type MachinePoolList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []MachinePool `json:"items"`
}
