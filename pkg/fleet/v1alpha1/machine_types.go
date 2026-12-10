package v1alpha1

import (
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// MachineSettings are what a machine has of its own, inline in a pool or in a Machine.
type MachineSettings struct {
	// Address is where the node's chalkd answers: a host or host:port. Empty until known.
	// +kubebuilder:validation:MinLength=1
	// +optional
	Address string `json:"address,omitempty"`
	// Configs are the machine's own MachineConfigs, which it gets after its cluster's and its
	// pool's.
	// +optional
	Configs []ConfigRef `json:"configs,omitempty"`
	// Files are the machine's own config files, which it gets after Configs: paths and globs
	// relative to the file that declares the machine. chalkctl reads them; the API server refuses
	// them, and chalkctl cluster import turns each into a MachineConfig.
	// +kubebuilder:validation:XValidation:rule="false",message="files is resolved by chalkctl; use chalkctl cluster import"
	// +optional
	Files []string `json:"files,omitempty"`
	// Facts are values about the machine that its pool's nodeTemplate reads as
	// machine.spec.facts, such as its root disk or rack.
	// +kubebuilder:validation:Type=object
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	Facts *apiextensionsv1.JSON `json:"facts,omitempty"`
	// Locked leaves the node out of runs over all of its cluster's nodes; a run that names the
	// node still includes it.
	// +optional
	Locked bool `json:"locked,omitempty"`
	// Fingerprint is the fingerprint of the certificate the node presents in maintenance mode,
	// as its console shows it, with or without "sha256:" and colons. When it is set, the
	// controller installs the node only if its certificate has this fingerprint. Without it, the
	// controller trusts the certificate the node presents first and records its fingerprint in
	// status.os.fingerprint. chalkctl does not read it.
	// +kubebuilder:validation:MinLength=1
	// +optional
	Fingerprint string `json:"fingerprint,omitempty"`
}

// MachineSpec is a Machine's spec.
type MachineSpec struct {
	// ClusterRef names the cluster the machine belongs to, which its pool's clusterRef names too.
	// It lets the cluster's objects be found by the cluster alone.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="clusterRef is immutable"
	ClusterRef LocalRef `json:"clusterRef"`
	// PoolRef names the pool the machine belongs to, which gives it its cluster, image and shared
	// config.
	PoolRef         LocalRef `json:"poolRef"`
	MachineSettings `json:",inline"`
}

// MachinePhase is where a Machine is in its life.
// +kubebuilder:validation:Enum=Pending;Maintenance;Installing;Running;Updating;Removing;Unreachable;Failed
type MachinePhase string

// The phases of a Machine.
const (
	MachinePending     MachinePhase = "Pending"
	MachineMaintenance MachinePhase = "Maintenance"
	MachineInstalling  MachinePhase = "Installing"
	MachineRunning     MachinePhase = "Running"
	MachineUpdating    MachinePhase = "Updating"
	MachineRemoving    MachinePhase = "Removing"
	// MachineUnreachable is a Machine whose node the controller could not reach, or that answered
	// as another node, when it last tried; its other status is what it last read.
	MachineUnreachable MachinePhase = "Unreachable"
	MachineFailed      MachinePhase = "Failed"
)

// MachineOS is what the node's chalkd reports about its system.
type MachineOS struct {
	// Fingerprint is the fingerprint of the node's chalkd certificate.
	// +optional
	Fingerprint string `json:"fingerprint,omitempty"`
	// RootHash is the root hash of the image the node runs.
	// +optional
	RootHash string `json:"rootHash,omitempty"`
	// StagedRootHash is the root hash of the image the node has staged for its next boot.
	// +optional
	StagedRootHash string `json:"stagedRootHash,omitempty"`
	// DesiredRootHash is the root hash of the image the machine's pool names, which the controller
	// upgrades the node to.
	// +optional
	DesiredRootHash string `json:"desiredRootHash,omitempty"`
	// CertificateNotAfter is when the node's chalkd certificate expires.
	// +optional
	CertificateNotAfter *metav1.Time `json:"certificateNotAfter,omitempty"`
	// CertificateRenewAt is from when the node's chalkd certificate is due for renewal, two
	// thirds into its lifetime.
	// +optional
	CertificateRenewAt *metav1.Time `json:"certificateRenewAt,omitempty"`
	// TrustGeneration is the generation of the trust the node holds.
	// +optional
	TrustGeneration int64 `json:"trustGeneration,omitempty"`
}

// MachineConfigVersions are the versions of the node's config: hashes of its documents with every
// Secret value replaced by the hash of that value.
type MachineConfigVersions struct {
	// Running is the version the node runs.
	// +optional
	Running string `json:"running,omitempty"`
	// Staged is the version the node has staged for its next boot.
	// +optional
	Staged string `json:"staged,omitempty"`
	// Desired is the version of the documents the controller would deliver.
	// +optional
	Desired string `json:"desired,omitempty"`
}

// MachineStatus is a Machine's status, the controller's view of the node.
type MachineStatus struct {
	// ObservedGeneration is the generation of the spec the status describes.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Phase is where the machine is in its life.
	// +optional
	Phase MachinePhase `json:"phase,omitempty"`
	// OS is what the node reports about its system.
	// +optional
	OS *MachineOS `json:"os,omitempty"`
	// Config are the versions of the node's config.
	// +optional
	Config *MachineConfigVersions `json:"config,omitempty"`
	// Update is where the node stands in its cluster's last run.
	// +optional
	Update *MachineUpdate `json:"update,omitempty"`
	// Conditions are the machine's conditions, such as Ready, UpToDate, AddressKnown and
	// Installed.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// Machine is a node of a MachinePool. Its name is the node's name, which install writes into the
// node's certificate, so a Machine is never renamed and its name never reused. A Machine is
// written by hand, or created by the controller from an entry of its pool's machines; the pool
// owns such a Machine, and the controller keeps it in line with the entry.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=cmach,categories=chalkos
// +kubebuilder:printcolumn:name="Cluster",type=string,JSONPath=`.spec.clusterRef.name`
// +kubebuilder:printcolumn:name="Pool",type=string,JSONPath=`.spec.poolRef.name`
// +kubebuilder:printcolumn:name="Address",type=string,JSONPath=`.spec.address`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Up-to-date",type=string,JSONPath=`.status.conditions[?(@.type=="UpToDate")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Machine struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec   MachineSpec   `json:"spec"`
	Status MachineStatus `json:"status,omitempty"`
}

// MachineList is a list of Machines.
//
// +kubebuilder:object:root=true
type MachineList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Machine `json:"items"`
}
