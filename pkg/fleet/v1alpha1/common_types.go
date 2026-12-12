package v1alpha1

// LabelCluster is the label of a cluster's objects that names the cluster: the controller sets it
// on a Machine to its pool's cluster, and on the Secret of a cluster's managed secrets store.
const LabelCluster = "fleet.chalkos.dev/cluster"

// AnnotationRelease on a paused Cluster, or on a Provision, makes the chalkos controller let go of
// it: it no longer reads or changes the nodes, and deleting its objects removes no node and no
// infrastructure. Removing the annotation takes the objects back.
const AnnotationRelease = "fleet.chalkos.dev/release"

// Condition types the design names.
const (
	// ConditionReady is a Cluster's or Machine's overall state.
	ConditionReady = "Ready"
	// ConditionUpToDate is whether a Machine runs its desired image and config.
	ConditionUpToDate = "UpToDate"
	// ConditionAddressKnown is whether a Machine has an address chalkd answers on.
	ConditionAddressKnown = "AddressKnown"
	// ConditionInstalled is whether chalkos is installed on a Machine.
	ConditionInstalled = "Installed"
	// ConditionProgressing is whether a run changes the cluster's nodes, and if not, why.
	ConditionProgressing = "Progressing"
	// ConditionStale is set on an Operation that ran a flavor operation whose outputs derive
	// from the cluster's materials: True once a rotation changed one of them.
	ConditionStale = "Stale"
	// ConditionInitialized is whether the cluster's bootstrap is recorded in the secrets store.
	ConditionInitialized = "Initialized"
	// ConditionReleased is whether the controller let go of a Cluster or a Provision, as
	// AnnotationRelease asks.
	ConditionReleased = "Released"
)

// LocalRef names an object of the same namespace.
type LocalRef struct {
	// Name of the object.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// ConfigRef names a MachineConfig of the namespace, or of the cluster files, whose documents a
// cluster, pool or machine gets.
type ConfigRef struct {
	// Name of the MachineConfig.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// RotationPolicy says whether the controller rotates material in its renewal window.
type RotationPolicy struct {
	// Auto rotates material in its renewal window without an operator.
	Auto bool `json:"auto"`
}

// Rollout are defaults of runs. A cluster sets them, and a pool narrows them: the smaller
// maxUnavailable and the shorter trial win, and disruption is allowed only where both allow it.
type Rollout struct {
	// MaxUnavailable is how many nodes an upgrade takes down at once.
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxUnavailable int32 `json:"maxUnavailable,omitempty"`
	// StopOnFailure is whether a run stops at its first failure.
	// +optional
	StopOnFailure *bool `json:"stopOnFailure,omitempty"`
	// Trial is the trial of a config apply, a duration such as 10m.
	// +kubebuilder:validation:MinLength=1
	// +optional
	Trial string `json:"trial,omitempty"`
	// AllowDisruption is whether a run, and a disrupt Operation's hold of a node, may pass a gate
	// that disrupts the workloads, such as a reboot that costs a cluster's quorum.
	// +optional
	AllowDisruption bool `json:"allowDisruption,omitempty"`
}
