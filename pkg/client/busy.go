package client

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/reason"
)

// MaxBusyWait bounds how long ApplyConfigWaiting calls a node again whose delivery check answers
// that it is busy.
const MaxBusyWait = 2 * time.Minute

// ConfigApplier is what ApplyConfigWaiting delivers through, as a Conn does.
type ConfigApplier interface {
	ApplyConfig(ctx context.Context, req *nodev1.ApplyConfigRequest) (*nodev1.ApplyConfigResponse, error)
}

// Busy reports whether err is a node's refusal of a delivery its image's delivery check found it
// too busy for, chalkos.dev/DELIVERY_BUSY, and how long to wait before delivering again.
func Busy(err error) (time.Duration, bool) {
	r, md := ReasonOf(err)
	if r != reason.DeliveryBusy {
		return 0, false
	}
	after, perr := time.ParseDuration(md["retryAfter"])
	if perr != nil || after <= 0 {
		after = time.Second
	}
	return after, true
}

// ApplyConfigWaiting delivers req through conn, and again after the delay the node names while its
// delivery check answers busy, up to MaxBusyWait in all. waiting is told why before each wait. It
// returns the last answer: a busy node's refusal once MaxBusyWait has passed.
func ApplyConfigWaiting(ctx context.Context, conn ConfigApplier, req *nodev1.ApplyConfigRequest, waiting func(why string, after time.Duration)) (*nodev1.ApplyConfigResponse, error) {
	until := time.Now().Add(MaxBusyWait)
	for {
		resp, err := conn.ApplyConfig(ctx, req)
		after, busy := Busy(err)
		if !busy || time.Now().Add(after).After(until) {
			return resp, err
		}
		why := err.Error()
		if ce, ok := errors.AsType[*connect.Error](err); ok {
			why = ce.Message()
		}
		waiting(why, after)
		select {
		case <-time.After(after):
		case <-ctx.Done():
			return nil, errors.Join(err, ctx.Err())
		}
	}
}
