package rotation

import (
	"context"
	"slices"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/sdk"
)

// Rotations is a flavor that runs kinds of rotation. The driver asks every flavor passed.
type Rotations interface {
	// Kinds are the rotations it runs, in the order a client names them.
	Kinds() []clustersecrets.RotationKind
	// CheckStart refuses to start a rotation of r's kind, as on a cluster without the nodes it
	// runs through. It runs before the rotation is saved; r.Rotation() is the zero Rotation of
	// the kind in its accept phase.
	CheckStart(ctx context.Context, r *Run) error
	// Converge converges the phase r.Rotation() is in on the nodes, a bounded unit of work, as
	// Run.Converge and Run.ConvergeInTurn do, and returns the nodes that have not confirmed it;
	// none once every node did. It runs on every Step, also once the phase is applied.
	Converge(ctx context.Context, r *Run) ([]NodeWait, error)
	// Complete runs, once every node confirmed a phase not yet applied, what follows it before
	// it is recorded applied, such as a restart of addons; a failed save repeats it, so it is
	// safe to repeat.
	Complete(ctx context.Context, r *Run) error
	// PausesAfter reports whether a rotation of kind pauses once every node applied phase. A
	// kind that does not pause after its refresh finishes without a pause.
	PausesAfter(kind clustersecrets.RotationKind, phase clustersecrets.Phase) bool
	// Paused returns what only the nodes can tell about the pause after r's phase, as Gate.Notes,
	// such as the Secrets that hold tokens of an old key; none is nil. What the operator does
	// next is the caller's to say.
	Paused(ctx context.Context, r *Run) ([]string, error)
	// FinishGuard returns the wait the finish of r's kind asks for, nil when it may run; now is
	// Request.Now where the kind pauses after its refresh, false otherwise. The driver sets the
	// Guard's Kind.
	FinishGuard(ctx context.Context, r *Run, now bool) (*Guard, error)
	// Finished says what the end of a rotation of kind leaves, as Finished.State and Advice.
	Finished(kind clustersecrets.RotationKind) (state, advice string)
}

// Revoking is a flavor that lists revoked nodes, which every rotation leaves out, and names the
// nodes that hold the node CA. The driver asks every flavor passed.
type Revoking interface {
	sdk.Flavor
	// RevokedNodes are the nodes the flavor lists as revoked, each with when it was, as
	// "since <time>"; r.Nodes() are every node passed.
	RevokedNodes(ctx context.Context, r *Run) (map[string]string, error)
	// NodeCAHolders are those of nodes that hold the node CA and renew node certificates with it.
	NodeCAHolders(nodes []Node) []string
	// PruneRevoked drops the revoked nodes the finished rotation of kind left nothing to let back
	// in, and returns a line saying what it dropped; its error is only warned of.
	PruneRevoked(ctx context.Context, r *Run, kind clustersecrets.RotationKind) (string, error)
}

// rotators are what runs each kind with the flavors: the driver's own for the OS CA and the node
// CA, then every flavor that runs kinds, in the flavors' order.
func rotators(flavors []sdk.Flavor) []Rotations {
	list := []Rotations{caRotations{}}
	for _, f := range flavors {
		if r, ok := f.(Rotations); ok {
			list = append(list, r)
		}
	}
	return list
}

// Kinds are the kinds of rotation the driver runs with the flavors: the OS CA's and the node CA's,
// then each flavor's, in the flavors' order.
func Kinds(flavors []sdk.Flavor) []clustersecrets.RotationKind {
	var kinds []clustersecrets.RotationKind
	for _, r := range rotators(flavors) {
		kinds = append(kinds, r.Kinds()...)
	}
	return kinds
}

// rotatorOf is what runs kind with the flavors; nil when nothing does.
func rotatorOf(flavors []sdk.Flavor, kind clustersecrets.RotationKind) Rotations {
	for _, r := range rotators(flavors) {
		if slices.Contains(r.Kinds(), kind) {
			return r
		}
	}
	return nil
}
