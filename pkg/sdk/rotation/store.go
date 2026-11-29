package rotation

import (
	"context"
	"errors"

	"github.com/trevex/chalkos/pkg/clustersecrets"
)

// ErrConflict is the error of a Store's Save when the stored secrets changed since the Load that
// returned the version. The Step that gets it saved nothing; the next Step loads again.
var ErrConflict = errors.New("the stored secrets changed since they were loaded")

// Transition is what a save changes in the rotation the secrets record.
type Transition string

const (
	// TransitionNone changes no phase, as a record of the revocations not refreshed.
	TransitionNone Transition = ""
	// TransitionBegin starts a rotation in its accept phase.
	TransitionBegin Transition = "begin"
	// TransitionApplied records that every node confirmed the phase the rotation is in.
	TransitionApplied Transition = "applied"
	// TransitionSwitch, TransitionRefresh and TransitionFinish move the rotation to that phase.
	TransitionSwitch  Transition = "switch"
	TransitionRefresh Transition = "refresh"
	TransitionFinish  Transition = "finish"
	// TransitionEnd forgets a rotation whose finish every node confirmed.
	TransitionEnd Transition = "end"
)

// Store keeps a cluster's secrets with a version that moves on with every save, such as a
// secrets file that one process holds locked, or a Kubernetes Secret and its resourceVersion.
// A Step calls Save only after its own Load, so a store may carry what it loaded with the secrets,
// such as a caller's own record, into that Save; it may Load again in between, before it
// delivers, to check the version did not move on. One Driver at a time steps a Store, as the
// Driver says: the version fences a writer's Save, not what it delivered before.
type Store interface {
	// Load returns the secrets as stored and their version, which Save compares. The secrets
	// share nothing with what the store holds, so the caller may change them.
	Load(ctx context.Context) (s clustersecrets.Secrets, version string, err error)
	// Save stores s unless the stored version moved on from version, and returns an error that
	// wraps ErrConflict then. t says what s changes in the rotation, so a store can write a record
	// of its own in the same update, such as a Cluster API provider's record of the running
	// rotation at TransitionBegin and of its outcome at TransitionEnd. The prune of the revoked
	// nodes runs after the end's Save, so Finished.Pruned and PruneFailed reach the caller only
	// in the Step's Progress, never a store's record.
	Save(ctx context.Context, s clustersecrets.Secrets, version string, t Transition) error
}
