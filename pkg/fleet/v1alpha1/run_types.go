package v1alpha1

import (
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ClusterRun is the record of the cluster's last run: a summary for kubectl and the engine's own
// record, which a run resumes from. The controller writes it, and so may any other executor that
// runs under the cluster's Lease; chalkctl does not take the Lease yet. Neither holds a Secret
// value: the writer redacts the values of the cluster's Secret documents from every line before it
// saves them.
type ClusterRun struct {
	// ID names the run, as prod-20261208-42; empty while the record holds only the token the last
	// command took.
	// +optional
	ID string `json:"id,omitempty"`
	// Kind is what the run does: deliver, upgrade, rollback or reboot.
	// +optional
	Kind string `json:"kind,omitempty"`
	// Executor names who ran it last, as controller/chalkos-controller-6d9f7-x2kq8 or
	// chalkctl/alice@x1.
	// +optional
	Executor string `json:"executor,omitempty"`
	// Fence is the token the run holds, as prod/42: the cluster and the generation every node
	// accepted from it.
	// +optional
	Fence string `json:"fence,omitempty"`
	// State is where the run stands: Running, Paused, Stopped, Failed, Fenced, Succeeded or
	// RolledBack.
	// +optional
	State string `json:"state,omitempty"`
	// Reason says why a run that is not Running stands where it does, as requested for a run
	// asked to stop, or the newer token that fenced it out.
	// +optional
	Reason string `json:"reason,omitempty"`
	// Started is when the run started.
	// +optional
	Started *metav1.Time `json:"started,omitempty"`
	// Updated is when its record was saved last.
	// +optional
	Updated *metav1.Time `json:"updated,omitempty"`
	// Target is the digest of the desired images and config versions the controller planned the
	// run from. The controller stops a run whose target is no longer the cluster's at its next safe
	// point and plans afresh. Empty for a run chalkctl started.
	// +optional
	Target string `json:"target,omitempty"`
	// Current are the nodes the run works on now.
	// +optional
	Current []string `json:"current,omitempty"`
	// Last is the last line of the run's trail. The full trail is in the writer's log.
	// +optional
	Last string `json:"last,omitempty"`
	// Version moves on with every save of Record. A writer saves only over the version it read.
	// +optional
	Version int64 `json:"version,omitempty"`
	// Record is the engine's run record, of the schema engine.chalkos.dev/v1alpha1.
	// +kubebuilder:validation:Type=object
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	Record *apiextensionsv1.JSON `json:"record,omitempty"`
}

// MachineUpdate is where the node stands in its cluster's run, as the run's record says.
type MachineUpdate struct {
	// Run is the ID of the run.
	Run string `json:"run"`
	// Delivery is how the run changes the node: live for config alone, reboot for an image.
	// +optional
	Delivery string `json:"delivery,omitempty"`
	// State is the node's state in the run, such as Pending, Staging, Rebooting, Trial or Done.
	State string `json:"state"`
	// Step is the ensure step the node is in, as ensure-booted.
	// +optional
	Step string `json:"step,omitempty"`
	// Dispatched is when the run sent the node its last change.
	// +optional
	Dispatched *metav1.Time `json:"dispatched,omitempty"`
	// Error is why the node failed in the run.
	// +optional
	Error string `json:"error,omitempty"`
}

// ResolvedImage is an image of a cluster's catalogue pinned to a digest. The controller resolves
// an image's reference once and upgrades to that digest; when the tag moves later, it reports the
// move and keeps the pinned digest until the operator asks it to resolve the reference again.
type ResolvedImage struct {
	// Reference is the reference the digest was resolved from, as ghcr.io/example/node-metal:v1.
	Reference string `json:"reference"`
	// Digest is the digest of the image's manifest the reference named, as sha256:3f1c….
	Digest string `json:"digest"`
	// ResolvedAt is when the controller resolved the reference.
	// +optional
	ResolvedAt *metav1.Time `json:"resolvedAt,omitempty"`
}
