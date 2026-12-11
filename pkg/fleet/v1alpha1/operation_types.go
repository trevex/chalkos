package v1alpha1

import (
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// RotateOperation rotates the cluster's CA, its node issuer, or a material or group of materials
// that the cluster's images declare, as chalkctl rotate <cluster>/<target> does.
// +kubebuilder:validation:XValidation:rule="self.target == oldSelf.target",message="a rotation's target cannot change; create another Operation"
// +kubebuilder:validation:XValidation:rule="!oldSelf.?finishNow.orValue(false) || self.?finishNow.orValue(false)",message="finishNow cannot be unset once set"
type RotateOperation struct {
	// Target is what rotates: ca for the cluster CA, node-issuer for its node issuer, or a
	// material or group of materials the cluster's images declare, as chalkctl rotate names it
	// after "<cluster>/".
	// +kubebuilder:validation:MinLength=1
	Target string `json:"target"`
	// FinishNow finishes without waiting for an overridable guard, as the cluster CA's old client
	// certificates or outputs not yet refreshed. It can be set at any time, also when the
	// Operation is created, and once set it stays set. It never removes an old value data still
	// needs: a guard that protects data is not overridable.
	// +optional
	FinishNow bool `json:"finishNow,omitempty"`
}

// RevokeOperation revokes a name's certificates issued until the Operation runs, on the cluster,
// or retires the name for good, as chalkctl node revoke does.
type RevokeOperation struct {
	// Name is the node's or client's name, which its certificates carry.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Reason is kept with the cutoff, as why the name was revoked.
	// +optional
	Reason string `json:"reason,omitempty"`
	// Retire retires the name: no certificate is ever issued for it again, and the cluster's own
	// software refuses it too. A retired name cannot be restored.
	// +optional
	Retire bool `json:"retire,omitempty"`
}

// NameOperation names one node, by the name its certificates carry.
type NameOperation struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// PruneRevokedOperation drops the cutoffs whose certificates have all expired.
type PruneRevokedOperation struct{}

// RenewOperation issues nodes of the cluster new node certificates from its node issuer, whether
// or not they are due.
// +kubebuilder:validation:XValidation:rule="self.?all.orValue(false) != (self.?nodes.orValue([]).size() > 0)",message="name nodes or set all, not both"
type RenewOperation struct {
	// Nodes are the nodes to renew.
	// +optional
	Nodes []string `json:"nodes,omitempty"`
	// All renews every node of the cluster, as after a rotation of the node issuer on a cluster
	// whose nodes do not renew their certificates themselves.
	// +optional
	All bool `json:"all,omitempty"`
}

// OperationOutput is where an output of a flavor's operation goes: a Secret the Operation owns, or
// the Operation's status. A credential goes to a Secret alone.
// +kubebuilder:validation:XValidation:rule="has(self.secret) != has(self.status)",message="an output goes to a secret or to the status"
type OperationOutput struct {
	// Secret names the Secret the output is written to, under the output's name. The Operation
	// owns it, so deleting the Operation deletes the Secret.
	// +optional
	Secret *LocalRef `json:"secret,omitempty"`
	// Status writes the output into status.outputs.
	// +optional
	Status *OutputToStatus `json:"status,omitempty"`
}

// OutputToStatus writes an output into the Operation's status.
type OutputToStatus struct{}

// RunOperation runs an operation that the descriptor of the cluster's images declares, as chalkctl
// run does.
type RunOperation struct {
	// Operation is "<flavor>/<operation>", as kubernetes/kubeconfig.
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?/[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Operation string `json:"operation"`
	// Args are the operation's arguments by name; those left out take their defaults.
	// +kubebuilder:validation:Type=object
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	Args *apiextensionsv1.JSON `json:"args,omitempty"`
	// Outputs say where each output the operation declares goes; every one must be named.
	// +optional
	Outputs map[string]OperationOutput `json:"outputs,omitempty"`
}

// OperationSpec is what an Operation does on its cluster: exactly one of its kinds.
//
// +kubebuilder:validation:XValidation:rule="[has(self.rotate), has(self.revoke), has(self.unrevoke), has(self.pruneRevoked), has(self.remove), has(self.renew), has(self.run), has(self.disrupt)].filter(x, x).size() == 1",message="an Operation does exactly one of rotate, revoke, unrevoke, pruneRevoked, remove, renew, run and disrupt"
// +kubebuilder:validation:XValidation:rule="self.clusterRef == oldSelf.clusterRef",message="clusterRef cannot change"
// +kubebuilder:validation:XValidation:rule="has(self.rotate) ? has(oldSelf.rotate) : self == oldSelf",message="an Operation's request cannot change, apart from a rotation's finishNow; create another Operation"
type OperationSpec struct {
	// ClusterRef names the cluster the Operation acts on, whose Lease it takes.
	ClusterRef LocalRef `json:"clusterRef"`
	// +optional
	Rotate *RotateOperation `json:"rotate,omitempty"`
	// +optional
	Revoke *RevokeOperation `json:"revoke,omitempty"`
	// Unrevoke drops a name's cutoff. A retired name cannot be unrevoked.
	// +optional
	Unrevoke *NameOperation `json:"unrevoke,omitempty"`
	// +optional
	PruneRevoked *PruneRevokedOperation `json:"pruneRevoked,omitempty"`
	// Remove runs the remove phase of the cluster's descriptor about the node and retires its
	// name. The controller creates it when an installed Machine is deleted.
	// +optional
	Remove *NameOperation `json:"remove,omitempty"`
	// +optional
	Renew *RenewOperation `json:"renew,omitempty"`
	// +optional
	Run *RunOperation `json:"run,omitempty"`
	// Disrupt holds the node for an interruption in place, as its Machine's disrupt request
	// asks: the steps of a reboot, with the reboot left to the infrastructure. The controller
	// creates it as <machine>-disrupt.
	// +optional
	Disrupt *NameOperation `json:"disrupt,omitempty"`
}

// OperationPhase is where an Operation stands.
// +kubebuilder:validation:Enum=Pending;Running;Paused;Succeeded;Failed
type OperationPhase string

const (
	// OperationPending waits to start: for the cluster's Lease, for an older Operation of the
	// cluster, or for a rotation the store records to end.
	OperationPending OperationPhase = "Pending"
	// OperationRunning holds the cluster's Lease and acts on its nodes.
	OperationRunning OperationPhase = "Running"
	// OperationPaused holds nothing: a rotation waits at its finish guards, or the Operation waits
	// to be tried again.
	OperationPaused OperationPhase = "Paused"
	// OperationSucceeded and OperationFailed are the ends.
	OperationSucceeded OperationPhase = "Succeeded"
	OperationFailed    OperationPhase = "Failed"
)

// RotationGuardKind is what a guard waits for.
// +kubebuilder:validation:Enum=Time;Hook;Outputs
type RotationGuardKind string

const (
	// GuardTime passes by itself at Until.
	GuardTime RotationGuardKind = "Time"
	// GuardHook passes once a hook of the cluster's flavor answers OK.
	GuardHook RotationGuardKind = "Hook"
	// GuardOutputs passes once every output derived from the rotated materials is refreshed.
	GuardOutputs RotationGuardKind = "Outputs"
)

// RotationGuard is a wait a rotation's finish asks for.
type RotationGuard struct {
	Kind RotationGuardKind `json:"kind"`
	// Name tells the guards of one rotation apart: clientCertificates, finishAfter, outputs, or
	// the flavor's name of a Hook guard.
	Name string `json:"name"`
	// Reason says what is waited for.
	Reason string `json:"reason"`
	// Until is when a Time guard passes by itself.
	// +optional
	Until *metav1.Time `json:"until,omitempty"`
	// Overridable is set when spec.rotate.finishNow goes past it.
	// +optional
	Overridable bool `json:"overridable,omitempty"`
	// Answer is a Hook guard's last answer: RETRY, DENIED <reason> or UNANSWERED.
	// +optional
	Answer string `json:"answer,omitempty"`
	// Outputs are the stale outputs an Outputs guard waits for, as "Operation <namespace>/<name>"
	// or a file's path.
	// +optional
	Outputs []string `json:"outputs,omitempty"`
	// Overdue is set once the guard has held longer than the flavor expects.
	// +optional
	Overdue bool `json:"overdue,omitempty"`
}

// OperationRotation is the rotation an Operation runs, as the cluster's store records it.
type OperationRotation struct {
	// Target is the rotation's target as chalkctl rotate names it: <cluster>/<name>.
	Target string `json:"target"`
	// Begun is when the rotation began; unset until it did.
	// +optional
	Begun *metav1.Time `json:"begun,omitempty"`
	// Phase is the phase the rotation is in: accept, switch, refresh or finish.
	// +optional
	Phase string `json:"phase,omitempty"`
	// Applied is set once every node confirmed the phase.
	// +optional
	Applied bool `json:"applied,omitempty"`
	// Guards are the waits the rotation's finish waits for.
	// +optional
	Guards []RotationGuard `json:"guards,omitempty"`
	// Asked is when the guards were last asked.
	// +optional
	Asked *metav1.Time `json:"asked,omitempty"`
	// Waiting are the nodes that have not confirmed the phase, as "<node>: waiting for <what>".
	// +optional
	Waiting []string `json:"waiting,omitempty"`
	// Finished says what the end of the rotation left and what the operator still does.
	// +optional
	Finished string `json:"finished,omitempty"`
}

// OperationRevocation is what a change of the cluster's lists did. The controller writes it before
// it writes the lists, so a resumed Operation writes the same cutoff and no other.
type OperationRevocation struct {
	// IssuedBefore is a revoke's cutoff.
	// +optional
	IssuedBefore *metav1.Time `json:"issuedBefore,omitempty"`
	// Pruned are the names a prune dropped.
	// +optional
	Pruned []string `json:"pruned,omitempty"`
	// TrustFrom and TrustTo are the cluster's trust generation before and after the change.
	TrustFrom int64 `json:"trustFrom"`
	// +optional
	TrustTo int64 `json:"trustTo,omitempty"`
	// Pushed counts the nodes that took the new trust; Unreachable are those that did not answer,
	// which get it with their next delivery.
	// +optional
	Pushed int32 `json:"pushed,omitempty"`
	// +optional
	Unreachable []string `json:"unreachable,omitempty"`
	// Pending is set when the cluster's flavor did not take the revocation, which its next run
	// tries again.
	// +optional
	Pending bool `json:"pending,omitempty"`
}

// OperationDisruption is where a disruption stands.
type OperationDisruption struct {
	// Record is the engine's record of the disruption run, as status.run.record of a Cluster.
	// +kubebuilder:validation:Type=object
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	Record *apiextensionsv1.JSON `json:"record,omitempty"`
	// Version moves on with every save of Record. A writer saves only over the version it read,
	// as with status.run.version of a Cluster.
	// +optional
	Version int64 `json:"version,omitempty"`
	// Approved is when the node was handed over; Returned when its request cleared after that.
	// +optional
	Approved *metav1.Time `json:"approved,omitempty"`
	// +optional
	Returned *metav1.Time `json:"returned,omitempty"`
}

// OperationOutputStatus is where an output went: the Secret, or its value.
type OperationOutputStatus struct {
	// +optional
	SecretRef *LocalRef `json:"secretRef,omitempty"`
	// Value is a non-credential output written into the status.
	// +optional
	Value string `json:"value,omitempty"`
}

// OperationRetry is the attempt that failed last, which the controller tries again.
type OperationRetry struct {
	// At is when it failed.
	At metav1.Time `json:"at"`
	// Error is why, redacted.
	Error string `json:"error"`
}

// MaterialVersion is what a flavor operation's run read of one managed material: the SHA-256
// fingerprint of the value it issued from or signed with, and those of the values trusted for it,
// as "sha256:" and 12 hex digits.
type MaterialVersion struct {
	Name   string   `json:"name"`
	Issuer string   `json:"issuer"`
	Trust  []string `json:"trust"`
}

// OperationStatus is where an Operation stands.
type OperationStatus struct {
	// ObservedGeneration is the generation of the spec the status describes.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Operation says what the Operation does, as "rotate prod/ca" or "revoke cp2 on prod".
	// +optional
	Operation string `json:"operation,omitempty"`
	// +optional
	Phase OperationPhase `json:"phase,omitempty"`
	// Executor names who runs it, as controller/<pod>/<operation>.
	// +optional
	Executor string `json:"executor,omitempty"`
	// Fence is the token it took last on the cluster's nodes, as prod/43.
	// +optional
	Fence string `json:"fence,omitempty"`
	// Started and Finished are when it first started and when it ended.
	// +optional
	Started *metav1.Time `json:"started,omitempty"`
	// +optional
	Finished *metav1.Time `json:"finished,omitempty"`
	// Last is the last line of its trail. The full trail is in the controller's log.
	// +optional
	Last string `json:"last,omitempty"`
	// Retry is the attempt that failed last, while the controller waits to try again.
	// +optional
	Retry *OperationRetry `json:"retry,omitempty"`
	// +optional
	Rotation *OperationRotation `json:"rotation,omitempty"`
	// +optional
	Revocation *OperationRevocation `json:"revocation,omitempty"`
	// +optional
	Disruption *OperationDisruption `json:"disruption,omitempty"`
	// Renewed are the nodes whose certificates it renewed.
	// +optional
	Renewed []string `json:"renewed,omitempty"`
	// Outputs are where a flavor operation's outputs went, by name.
	// +optional
	Outputs map[string]OperationOutputStatus `json:"outputs,omitempty"`
	// Materials are the versions of the materials a flavor operation's outputs derive from, as its
	// last successful run read them. The condition Stale compares them with the cluster's.
	// +optional
	Materials []MaterialVersion `json:"materials,omitempty"`
	// Expires is when the first certificate the last successful run issued expires.
	// +optional
	Expires *metav1.Time `json:"expires,omitempty"`
	// Refreshed is when the controller last ran the operation again for stale outputs.
	// +optional
	Refreshed *metav1.Time `json:"refreshed,omitempty"`
	// Conditions are the Operation's conditions: Progressing says why it stands where it does;
	// Stale, on a flavor operation whose outputs derive from the cluster's materials, whether a
	// rotation made them stale.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// Operation is a one-off request on a cluster: rotate its CA, its node issuer or a material,
// revoke, retire or unrevoke a name, prune its revocation list, remove a node, renew node
// certificates, run an operation of the cluster's flavor, or hold a node for a disruption. The
// controller runs each Operation once, under the cluster's Lease, except a flavor operation whose
// outputs derive from the cluster's materials, which it runs again when they go stale; running one
// again otherwise means creating another. Who may create which kind is checked against the virtual
// subresource operations/core.<kind> or operations/<flavor>.<operation>.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=cop,categories=chalkos
// +kubebuilder:printcolumn:name="Cluster",type=string,JSONPath=`.spec.clusterRef.name`
// +kubebuilder:printcolumn:name="Operation",type=string,JSONPath=`.status.operation`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Stale",type=string,JSONPath=`.status.conditions[?(@.type=="Stale")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Operation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec   OperationSpec   `json:"spec"`
	Status OperationStatus `json:"status,omitempty"`
}

// OperationList is a list of Operations.
//
// +kubebuilder:object:root=true
type OperationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Operation `json:"items"`
}
