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
	// Images are the images the cluster's nodes run, by name, which its pools name in imageName.
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.matches('^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$'))",message="image names are lower-case letters, digits, '-' and '.'"
	// +optional
	Images map[string]Image `json:"images,omitempty"`
	// Configs are MachineConfigs every node of the cluster gets, before its pool's and its own.
	// +optional
	Configs []ConfigRef `json:"configs,omitempty"`
	// Files are config files every node of the cluster gets after Configs: paths and globs
	// relative to the file that declares the Cluster. chalkctl reads them; the API server refuses
	// them, and chalkctl cluster import turns each into a MachineConfig.
	// +kubebuilder:validation:XValidation:rule="false",message="files is resolved by chalkctl; use chalkctl cluster import"
	// +optional
	Files []string `json:"files,omitempty"`
	// Secrets is where the cluster's secrets are. Without it the controller keeps them in a Secret
	// it creates, named <cluster>-secrets.
	// +optional
	Secrets *SecretsSource `json:"secrets,omitempty"`
	// BootstrapClients are what an install presents to a machine whose image carries a Bootstrap
	// CA: the first of them that CA issued, else the cluster's admin certificate. The controller
	// reads the Secrets; chalkctl reads the files of the same documents.
	// +optional
	BootstrapClients []BootstrapClient `json:"bootstrapClients,omitempty"`
	// Rollout are the defaults of the cluster's runs, which a pool narrows.
	// +optional
	Rollout *Rollout `json:"rollout,omitempty"`
	// RotationPolicy says whether the controller rotates the cluster's CAs and materials in their
	// renewal window.
	// +optional
	RotationPolicy *RotationPolicy `json:"rotationPolicy,omitempty"`
	// Paused stops the controller from acting on the cluster.
	// +kubebuilder:default=false
	// +optional
	Paused bool `json:"paused,omitempty"`
}

// Image is an image of the cluster's catalogue.
type Image struct {
	// Source is where the image comes from.
	Source ImageSource `json:"source"`
}

// ImageSource is where an image comes from. The controller reads images from OCI registries
// alone; chalkctl also takes the directory of an image build.
// +kubebuilder:validation:XValidation:rule="has(self.oci) || has(self.directory)",message="oci names the image's reference in a registry"
type ImageSource struct {
	// Directory is an image build's directory, relative to the file that declares the Cluster.
	// chalkctl reads it; the API server refuses it.
	// +kubebuilder:validation:XValidation:rule="false",message="directory is read by chalkctl; push the image with chalkbuild push and name its oci reference"
	// +optional
	Directory string `json:"directory,omitempty"`
	// OCI is the image's reference in an OCI registry, with a tag or a digest, such as
	// ghcr.io/example/node-metal:v1.
	// +kubebuilder:validation:MinLength=1
	// +optional
	OCI string `json:"oci,omitempty"`
}

// SecretsSource is where the cluster's secrets are: a Kubernetes Secret of the namespace.
// chalkctl also takes a secrets file.
type SecretsSource struct {
	// File is a secrets file, relative to the file that declares the Cluster. chalkctl reads it;
	// the API server refuses it.
	// +kubebuilder:validation:XValidation:rule="false",message="file is read by chalkctl; use chalkctl cluster import, which moves the secrets file into a Secret"
	// +optional
	File *SecretsFile `json:"file,omitempty"`
	// SecretRef names a Kubernetes Secret that holds the secrets.
	// +optional
	SecretRef *LocalRef `json:"secretRef,omitempty"`
}

// SecretsFile is a secrets file of chalkctl's.
type SecretsFile struct {
	// Path of the file, relative to the file that declares the Cluster.
	// +kubebuilder:validation:MinLength=1
	Path string `json:"path"`
}

// BootstrapClient is a client certificate of a Bootstrap CA, with its key, that installs the
// cluster's machines in maintenance mode when their image carries that CA: exactly one of a
// kubernetes.io/tls Secret, which the controller reads, and a file, which chalkctl reads.
// +kubebuilder:validation:XValidation:rule="has(self.file) != has(self.secretRef)",message="a bootstrap client names exactly one of file and secretRef"
type BootstrapClient struct {
	// File is a PEM file of the certificate and its key, relative to the file that declares the
	// Cluster, as chalkbuild bootstrap-ca client writes it. chalkctl reads it; the API server
	// refuses it.
	// +kubebuilder:validation:XValidation:rule="false",message="file is read by chalkctl; use chalkctl cluster import, which moves it into a kubernetes.io/tls Secret"
	// +optional
	File *BootstrapClientFile `json:"file,omitempty"`
	// SecretRef names a kubernetes.io/tls Secret of the namespace that holds the certificate and
	// its key.
	// +optional
	SecretRef *LocalRef `json:"secretRef,omitempty"`
}

// BootstrapClientFile is a file of a bootstrap client.
type BootstrapClientFile struct {
	// Path of the file, relative to the file that declares the Cluster.
	// +kubebuilder:validation:MinLength=1
	Path string `json:"path"`
}

// ClusterMember is a member of a cluster, from any of its pools.
type ClusterMember struct {
	// Name is the Machine's name.
	Name string `json:"name"`
	// Pool is the Machine's pool.
	// +optional
	Pool string `json:"pool,omitempty"`
	// Provision is the Provision that made the member's Machine, if one did.
	// +optional
	Provision string `json:"provision,omitempty"`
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
	// Images are the cluster's images pinned to the digests their references named when the
	// controller resolved them, by the name of spec.images.
	// +optional
	Images map[string]ResolvedImage `json:"images,omitempty"`
	// Trust is the cluster's trust as its secrets store records it. Nothing in it is secret.
	// +optional
	Trust *ClusterTrust `json:"trust,omitempty"`
	// Run is the record of the cluster's last run.
	// +optional
	Run *ClusterRun `json:"run,omitempty"`
	// Conditions are the cluster's conditions.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// Cluster is a cluster: the flavor its images carry, the images, the config its nodes get, where
// its secrets are and its defaults for runs. Its nodes are the Machines of the MachinePools that
// name it. A namespace holds any number of Clusters, each managed on its own.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories=chalkos
// +kubebuilder:printcolumn:name="Flavor",type=string,JSONPath=`.spec.flavor`
// +kubebuilder:printcolumn:name="Trust",type=integer,JSONPath=`.status.trust.generation`,priority=1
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
