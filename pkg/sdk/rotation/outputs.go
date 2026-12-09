package rotation

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/sdk/operation"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// Outputs are the outputs derived from a cluster's materials that a caller keeps track of, as the
// controller's Operations or chalkctl's outputs record.
type Outputs interface {
	// Derived lists the tracked outputs derived from any of the materials named, with the
	// versions their last successful run recorded.
	Derived(ctx context.Context, materials []string) ([]TrackedOutput, error)
}

// TrackedOutput is one tracked output, or the outputs of one run.
type TrackedOutput struct {
	// ID names it for the operator: "Operation site/alice-kubeconfig", or a file's path.
	ID string
	// Operation is "<flavor>/<operation>".
	Operation string
	Materials []operation.MaterialVersion
	// Expires is when its certificate expires; zero for an output without one.
	Expires time.Time
	// Refresh says how it is refreshed: a chalkctl command, or "the controller runs it again".
	Refresh string
}

// StaleOutput is a tracked output a guard waits for, and the materials it is stale for.
type StaleOutput struct {
	TrackedOutput
	Changed []string
}

// outputsGuard is the guard of the outputs derived from the materials r's rotation changes that
// were made before every node accepted the new values: they trust or were issued by the old value
// alone, which the finish stops trusting. An output counts as refreshed once its versions equal
// the secrets', once its certificate expired, or once the caller no longer tracks it. nil when
// none is stale, when outputs is nil, and for a rotation that changes no material, as the cluster
// CA's and the node issuer's.
func outputsGuard(ctx context.Context, r *Run, outputs Outputs) (*Guard, error) {
	names := r.Rotation().Materials
	if outputs == nil || len(names) == 0 {
		return nil, nil
	}
	tracked, err := outputs.Derived(ctx, names)
	if err != nil {
		return nil, fmt.Errorf("the outputs derived from %s: %w", strings.Join(names, ", "), err)
	}
	// Versions are asked of the materials the outputs recorded alone: an output derives from an
	// x509-ca or a signing key, and a rotation may change other materials too.
	var recorded []string
	for _, o := range tracked {
		for _, v := range o.Materials {
			if slices.Contains(names, v.Name) {
				recorded = append(recorded, v.Name)
			}
		}
	}
	if len(recorded) == 0 {
		return nil, nil
	}
	now, err := operation.Versions(r.Secrets(), recorded)
	if err != nil {
		return nil, err
	}
	var stale []StaleOutput
	for _, o := range tracked {
		if !o.Expires.IsZero() && !time.Now().Before(o.Expires) {
			continue
		}
		if changed := operation.Changed(only(o.Materials, names), now); len(changed) > 0 {
			stale = append(stale, StaleOutput{o, changed})
		}
	}
	if len(stale) == 0 {
		return nil, nil
	}
	verb := "were"
	if len(stale) == 1 {
		verb = "was"
	}
	return &Guard{Kind: GuardOutputs, Name: "outputs", Overridable: true, Outputs: stale,
		Reason: fmt.Sprintf("%s derived from %s %s issued by the old value, which the finish stops trusting",
			strs.Count(len(stale), "output"), strings.Join(changedOf(stale), ", "), verb)}, nil
}

// only are the versions of vs of the materials named.
func only(vs []operation.MaterialVersion, names []string) []operation.MaterialVersion {
	return slices.DeleteFunc(slices.Clone(vs), func(v operation.MaterialVersion) bool { return !slices.Contains(names, v.Name) })
}

// changedOf are the materials the stale outputs are stale for, sorted, each once.
func changedOf(stale []StaleOutput) []string {
	var out []string
	for _, s := range stale {
		out = append(out, s.Changed...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
