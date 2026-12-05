package flavor

import (
	"github.com/trevex/chalkos/pkg/clustersecrets"
	sdkrotation "github.com/trevex/chalkos/pkg/sdk/rotation"
)

// RotationAdvice is a plugin whose SDK flavor runs rotations of targets: it says what chalkctl rotate
// prints of them where the SDK's texts name no command. chalkctl asks every plugin it knows; each
// leaves what is not of its kinds as it is.
type RotationAdvice interface {
	// PauseLines are the lines chalkctl rotate prints at the pause g of the rotation rot of the
	// nodes, the gate's notes among them: what the operator does before the rotation continues,
	// and how. They are nil for a target of another flavor.
	PauseLines(g sdkrotation.Gate, rot clustersecrets.Rotation, nodes []sdkrotation.Node) []string
	// GuardError refuses the finish the guard g holds back, saying how to finish once it passes;
	// nil for a guard of another flavor's target.
	GuardError(g sdkrotation.Guard) error
	// FinishAdvice is advice, the Finished.Advice of a rotation of target, naming the command
	// that does what it advises.
	FinishAdvice(target clustersecrets.Target, advice string) string
	// PrunedLine is a line of Finished.Pruned of a rotation of the cluster ("" for the OS CA's,
	// over several) naming the commands it advises.
	PrunedLine(cluster, line string) string
	// StepError is err, the error of a Step or of the phase it ran, with the advice chalkctl
	// rotate gives for it; err itself without any. again is the command that repeats the Step,
	// such as chalkctl rotate <target> --resume.
	StepError(err error, again string) error
}
