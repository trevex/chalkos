package chalkctl

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// NotifyContext is parent ended by SIGINT or SIGTERM, as chalkctl's main runs its commands with:
// the first SIGINT, as Ctrl-C sends it, stops an engine run at its next safe point, saying so on
// stderr, and ends the context only when no run listens; the second ends it. SIGTERM ends it at
// once, as a service manager that stops chalkctl waits for no safe point. Once the context ended,
// the next signal kills the process. stop releases the signals.
func NotifyContext(parent context.Context, stderr io.Writer) (ctx context.Context, stop func()) {
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	ctx, cancel := notifyContext(parent, stderr, sigs)
	release := func() { signal.Stop(sigs) }
	context.AfterFunc(ctx, release)
	return ctx, func() {
		release()
		cancel()
	}
}

// notifyContext is NotifyContext of the signals sigs receives.
func notifyContext(parent context.Context, stderr io.Writer, sigs <-chan os.Signal) (context.Context, func()) {
	stopper := engine.NewStopper()
	ctx, cancel := context.WithCancel(engine.WithStopper(parent, stopper))
	go func() {
		for first := true; ; first = false {
			select {
			case sig := <-sigs:
				if first && sig != syscall.SIGTERM && stopper.Stop() {
					fmt.Fprintln(stderr, "chalkctl: stopping at the next safe point (press Ctrl-C again to stop now)")
					continue
				}
				cancel()
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	return ctx, cancel
}
