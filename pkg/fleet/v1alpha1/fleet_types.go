package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// FleetSpec is a Fleet's spec.
type FleetSpec struct {
	// Images are the images the nodes run, by name, which pools name in imageName.
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.matches('^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$'))",message="image names are lower-case letters, digits, '-' and '.'"
	// +optional
	Images map[string]Image `json:"images,omitempty"`
	// Files are config documents every node of the fleet gets, before those of its cluster, its
	// pool and its own.
	// +optional
	Files []File `json:"files,omitempty"`
	// Secrets is where the fleet's secrets are. Without it the controller keeps them in a Secret
	// it creates, named <fleet>-secrets.
	// +optional
	Secrets *SecretsSource `json:"secrets,omitempty"`
	// RotationPolicy says whether the controller rotates material in its renewal window.
	// +optional
	RotationPolicy *RotationPolicy `json:"rotationPolicy,omitempty"`
	// Paused stops the controller from acting on the fleet.
	// +optional
	Paused bool `json:"paused,omitempty"`
}

// Image is an image of the fleet's catalogue.
type Image struct {
	// Source is where the image comes from.
	Source ImageSource `json:"source"`
}

// ImageSource is where an image comes from. The controller reads images from OCI registries
// alone; chalkctl also takes the directory of an image build.
type ImageSource struct {
	// OCI is the image's reference in an OCI registry, with a tag or a digest, such as
	// ghcr.io/example/node-metal:v1.
	// +kubebuilder:validation:MinLength=1
	OCI string `json:"oci"`
}

// SecretsSource is where the fleet's secrets are. The controller reads a Kubernetes Secret alone;
// chalkctl also takes a secrets file.
type SecretsSource struct {
	// SecretRef names a Kubernetes Secret that holds the secrets.
	SecretRef LocalRef `json:"secretRef"`
}

// FleetStatus is a Fleet's status.
type FleetStatus struct {
	// Images are the fleet's images pinned to the digests their references named when the
	// controller resolved them, by the name of spec.images.
	// +optional
	Images map[string]ResolvedImage `json:"images,omitempty"`
	// Conditions are the fleet's conditions.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// Fleet is the fleet: the images its nodes run, the config every node gets and where its
// secrets are. A namespace holds one fleet: one Fleet, and the Clusters, MachinePools, Machines
// and MachineConfigs of that fleet.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories=chalkos
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Paused",type=boolean,JSONPath=`.spec.paused`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Fleet struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   FleetSpec   `json:"spec,omitempty"`
	Status FleetStatus `json:"status,omitempty"`
}

// FleetList is a list of Fleets.
//
// +kubebuilder:object:root=true
type FleetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Fleet `json:"items"`
}
