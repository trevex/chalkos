package client

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// busyNode answers busy the first busy calls, then applies.
type busyNode struct {
	t           *testing.T
	busy, calls int
}

// refusal is a node's answer with the code, message and reason.
func refusal(t *testing.T, code connect.Code, msg string, r reason.Reason, md map[string]string) error {
	err := connect.NewError(code, msg)
	if !r.IsZero() {
		d, derr := NewReasonDetail(r, md)
		if derr != nil {
			t.Fatal(derr)
		}
		err = err.WithDetail(d)
	}
	return err
}

func (b *busyNode) ApplyConfig(context.Context, *nodev1.ApplyConfigRequest) (*nodev1.ApplyConfigResponse, error) {
	b.calls++
	if b.calls <= b.busy {
		return nil, refusal(b.t, connect.CodeAborted, "acmedb/check-delivery: a member joins (retry in 5s)",
			reason.DeliveryBusy, map[string]string{"hook": "check-delivery", "retryAfter": "5s"})
	}
	return &nodev1.ApplyConfigResponse{}, nil
}

func TestApplyConfigWaitingWaitsOutABusyNode(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		node := &busyNode{t: t, busy: 2}
		var why []string
		start := time.Now()
		_, err := ApplyConfigWaiting(t.Context(), node, &nodev1.ApplyConfigRequest{}, func(w string, after time.Duration) {
			why = append(why, w)
		})
		if err != nil || node.calls != 3 || time.Since(start) != 10*time.Second {
			t.Errorf("err %v after %d calls and %v", err, node.calls, time.Since(start))
		}
		if len(why) != 2 || why[0] != "acmedb/check-delivery: a member joins (retry in 5s)" {
			t.Errorf("waiting was told %q", why)
		}
	})
}

func TestApplyConfigWaitingGivesUp(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		node := &busyNode{t: t, busy: 1000}
		start := time.Now()
		_, err := ApplyConfigWaiting(t.Context(), node, &nodev1.ApplyConfigRequest{}, func(string, time.Duration) {})
		if _, busy := Busy(err); !busy || time.Since(start) > MaxBusyWait {
			t.Errorf("err %v after %v", err, time.Since(start))
		}
	})
}

func TestBusyIsTheDeliveryChecksAnswer(t *testing.T) {
	if _, busy := Busy(refusal(t, connect.CodeAborted, "an upgrade runs", reason.Reason{}, nil)); busy {
		t.Error("another refusal counts as busy")
	}
}
