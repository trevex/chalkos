package chalkctl

import (
	"context"
	"os"
	"syscall"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// chanWriter sends each write to its channel.
type chanWriter chan string

func (w chanWriter) Write(p []byte) (int, error) {
	w <- string(p)
	return len(p), nil
}

// The first signal stops a run that listens at its next safe point and says so; the second ends
// the context. Without a run that listens, the first ends it.
func TestNotifyContext(t *testing.T) {
	for _, listening := range []bool{true, false} {
		sigs := make(chan os.Signal, 2)
		stderr := make(chanWriter, 1)
		ctx, stop := notifyContext(context.Background(), stderr, sigs)
		stopper := engine.StopperOf(ctx)
		if listening {
			stopper.Listen(t)
		}
		sigs <- os.Interrupt
		if listening {
			if line := <-stderr; line != "chalkctl: stopping at the next safe point (press Ctrl-C again to stop now)\n" || ctx.Err() != nil {
				t.Errorf("after the first signal: %v, %q", ctx.Err(), line)
			}
			sigs <- os.Interrupt
		}
		<-ctx.Done()
		stop()
	}
}

// SIGTERM ends the context at once, though a run listens: no safe point is waited for.
func TestNotifyContextTerminates(t *testing.T) {
	sigs := make(chan os.Signal, 1)
	stderr := make(chanWriter, 1)
	ctx, stop := notifyContext(context.Background(), stderr, sigs)
	defer stop()
	engine.StopperOf(ctx).Listen(t)
	sigs <- syscall.SIGTERM
	<-ctx.Done()
	if len(stderr) > 0 {
		t.Errorf("SIGTERM asked the run to stop at its next safe point: %q", <-stderr)
	}
}
