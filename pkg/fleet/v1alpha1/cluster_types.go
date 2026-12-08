package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ClusterSpec is a Cluster's spec.
type ClusterSpec struct {
	// Flavor is the flavor every image of the cluster carries; left out for images without one.
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`
	// +optional
	Flavor string `json:"flavor,omitempty"`
	// DependsOn are clusters that runs over the whole fleet bring up to date first.
	// +optional
	DependsOn []LocalRef `json:"dependsOn,omitempty"`
	// Files are config documents every node of the cluster gets, after the Fleet's and before its
	// pool's and its own.
	// +optional
	Files []File `json:"files,omitempty"`
	// Rollout are the defaults of the cluster's runs, which a pool narrows.
	// +optional
	Rollout *Rollout `json:"rollout,omitempty"`
	// RotationPolicy says whether the controller rotates the cluster's material in its renewal
	// window, over the Fleet's.
	// +optional
	RotationPolicy *RotationPolicy `json:"rotationPolicy,omitempty"`
	// Paused stops the controller from acting on the cluster.
	// +optional
	Paused bool `json:"paused,omitempty"`
}

// ClusterMember is a member of a cluster, from any of its pools.
type ClusterMember struct {
	// Name is the Machine's name.
	Name string `json:"name"`
	// Pool is the Machine's pool.
	// +optional
	Pool string `json:"pool,omitempty"`
	// Address is where the node's chalkd answers.
	// +optional
	Address string `json:"address,omitempty"`
	// Role is the node's role in the cluster's flavor, such as coordinator.
	// +optional
	Role string `json:"role,omitempty"`
	// State is the member's state, such as Ready or Joining.
	// +optional
	State string `json:"state,omitempty"`
}

// ClusterStatus is a Cluster's status.
type ClusterStatus struct {
	// ObservedGeneration is the generation of the spec the status describes.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Members are the machines of every pool of the cluster.
	// +listType=map
	// +listMapKey=name
	// +optional
	Members []ClusterMember `json:"members,omitempty"`
	// Run is the record of the cluster's last run.
	// +optional
	Run *ClusterRun `json:"run,omitempty"`
	// Conditions are the cluster's conditions.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// Cluster is a cluster of the fleet: the flavor its images carry, the config its nodes get and
// its defaults for runs. Its nodes are the Machines of the MachinePools that name it.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories=chalkos
// +kubebuilder:printcolumn:name="Flavor",type=string,JSONPath=`.spec.flavor`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Paused",type=boolean,JSONPath=`.spec.paused`
// +kubebuilder:printcolumn:name="Run",type=string,JSONPath=`.status.run.state`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Cluster struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ClusterSpec   `json:"spec,omitempty"`
	Status ClusterStatus `json:"status,omitempty"`
}

// ClusterList is a list of Clusters.
//
// +kubebuilder:object:root=true
type ClusterList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Cluster `json:"items"`
}
