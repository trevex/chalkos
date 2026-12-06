package sdk_test

import (
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/chalkos-dev/chalkos/pkg/check"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/outputs"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
	"github.com/chalkos-dev/chalkos/pkg/rules"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/storage"
)

// nodeError is an error as a node answers with it, with the reason when there is one.
func nodeError(t *testing.T, code connect.Code, r reason.Reason, md map[string]string) error {
	t.Helper()
	err := connect.NewError(code, "refused")
	if r.IsZero() {
		return err
	}
	detail, derr := client.NewReasonDetail(r, md)
	if derr != nil {
		t.Fatal(derr)
	}
	return err.WithDetail(detail)
}

// configRefused is the metadata of every refusal by an image's own checks.
var configRefused = reason.ConfigRefusedMetadata()

// A refusal of config by an image that stands is told apart from other failures, locally and on a
// node, by its reason or metadata, never by its code or message; a refusal that may pass next time
// is not one.
func TestRefused(t *testing.T) {
	unmet := &check.Refusal{Stage: check.StageRules, Message: "the rule fails", Failures: []rules.Failure{{Refusal: refusals.Refusal{Message: "the rule fails"}}}}
	vetoed := &check.Refusal{Stage: check.StageValidators, Failed: []outputs.Failure{{Name: "veto", Refusals: []refusals.Refusal{{Kind: "Demo", Name: "one"}}}}}
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"rules not met":                     {fmt.Errorf("the config of w1: %w", unmet), true},
		"a set refused":                     {&check.Refusal{Stage: check.StageConfig, Message: "no such kind"}, true},
		"a validator's refusal":             {vetoed, true},
		"a rule's reason":                   {&check.Refusal{Stage: check.StageRules, Reason: storage.ReasonNoFallbackSecret}, true},
		"a rule that cannot be evaluated":   {&check.Refusal{Stage: check.StageRules, Message: "cannot check: fact share"}, false},
		"a program that failed":             {&check.Refusal{Stage: check.StageOutputs, Failed: []outputs.Failure{{Name: "demo", Problem: "its renderer failed (exit 3)"}}}, false},
		"a node's refusal":                  {nodeError(t, connect.CodeFailedPrecondition, reason.ConfigRefused, configRefused), true},
		"a node's refusal by a set":         {nodeError(t, connect.CodeInvalidArgument, reason.ConfigRefused, configRefused), true},
		"a node's refusal by a rule reason": {nodeError(t, connect.CodeFailedPrecondition, storage.ReasonNoFallbackSecret, configRefused), true},
		"an outside rule's reason":          {nodeError(t, connect.CodeFailedPrecondition, reason.Reason{Domain: "db.acme.example", Name: "ENGINE_CHANGE"}, configRefused), true},
		"another reason":                    {nodeError(t, connect.CodeFailedPrecondition, reason.TrialRecordUnreadable, nil), false},
		"a precondition alone":              {nodeError(t, connect.CodeFailedPrecondition, reason.Reason{}, nil), false},
		"another error":                     {errors.New("connection refused"), false},
		"no error":                          {nil, false},
	} {
		if got := sdk.Refused(tc.err); got != tc.want {
			t.Errorf("%s: Refused(%v) = %v, want %v", name, tc.err, got, tc.want)
		}
	}
}
