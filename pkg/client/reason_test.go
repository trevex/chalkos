package client

import (
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/trevex/chalkos/pkg/reason"
)

// ReasonOf finds a detailed error's reason deep in a tree, and a node's ReasonDetail in a connect
// error's details, with its metadata.
func TestReasonOf(t *testing.T) {
	local := detailed{reason.TrialRecordUnreadable, map[string]string{"attempt": "2"}}
	wrapped := fmt.Errorf("deliver: %w", errors.Join(errors.New("other"), local))
	if r, md := ReasonOf(wrapped); r != reason.TrialRecordUnreadable || md["attempt"] != "2" {
		t.Errorf("ReasonOf(wrapped) = %v, %v", r, md)
	}
	bootstrapped := reason.Reason{Domain: "kubernetes.chalkos.dev", Name: "BOOTSTRAPPED_ALREADY"}
	d, err := NewReasonDetail(bootstrapped, map[string]string{"a": "b"})
	if err != nil {
		t.Fatal(err)
	}
	remote := connect.NewError(connect.CodeFailedPrecondition, "bootstrapped").WithDetail(d)
	if r, md := ReasonOf(fmt.Errorf("bootstrap cp1: %w", remote)); r != bootstrapped || md["a"] != "b" {
		t.Errorf("ReasonOf(remote) = %v, %v", r, md)
	}
	if !IsReason(remote, bootstrapped) || IsReason(remote, reason.ConfigRefused) || IsReason(nil, reason.Reason{}) {
		t.Error("IsReason matches the wrong reason")
	}
	if r, md := ReasonOf(errors.New("plain")); !r.IsZero() || md != nil {
		t.Errorf("a plain error has %v, %v", r, md)
	}
}

type detailed struct {
	r  reason.Reason
	md map[string]string
}

func (d detailed) Error() string                                    { return "detailed" }
func (d detailed) ReasonDetail() (reason.Reason, map[string]string) { return d.r, d.md }
