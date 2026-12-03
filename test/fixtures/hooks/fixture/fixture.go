// Package fixture is the hooks of the test image's fixture hook program: a read hook that echoes,
// a write hook that retries once, a hook that denies, and one with a credential.
package fixture

import (
	"context"
	"log/slog"
	"time"

	"github.com/trevex/chalkos/pkg/hook"
)

type echoArgs struct {
	Message string `json:"message"`
}

// echoFacts' Peers stay nil, which encodes as null.
type echoFacts struct {
	Message string   `json:"message"`
	Self    string   `json:"self"`
	Peers   []string `json:"peers"`
}

type tokenArgs struct {
	Token string `json:"token" chalkos:"credential"`
}

type countFacts struct {
	Attempt uint32 `json:"attempt"`
}

// Handlers are the fixture's hooks.
func Handlers() []hook.Handler {
	return []hook.Handler{
		hook.Read("echo", func(_ context.Context, c hook.Call, a echoArgs) hook.Result[echoFacts] {
			slog.Info("echo", "message", a.Message, "attempt", c.Attempt)
			return hook.OK(echoFacts{Message: a.Message, Self: c.Self}, "echoed %q", a.Message)
		}),
		hook.Write("settle", func(_ context.Context, c hook.Call, _ hook.None) hook.Result[countFacts] {
			if c.Attempt < 2 {
				return hook.Retry[countFacts](time.Second, "settling, attempt %d", c.Attempt)
			}
			return hook.OK(countFacts{Attempt: c.Attempt}, "settled at attempt %d", c.Attempt)
		}),
		hook.Read("refuse", func(context.Context, hook.Call, hook.None) hook.Result[hook.None] {
			return hook.Denied[hook.None]("NOT_TODAY", "the fixture refuses")
		}, hook.Reasons("NOT_TODAY")),
		hook.Read("token", func(_ context.Context, _ hook.Call, a tokenArgs) hook.Result[hook.None] {
			slog.Info("logging in", "token", a.Token)
			return hook.OK(hook.None{}, "logged in")
		}),
	}
}
