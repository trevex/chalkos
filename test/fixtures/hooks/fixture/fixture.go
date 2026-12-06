// Package fixture is the hooks of the test image's fixture hook program: a read hook that echoes,
// a write hook that retries once, a hook that denies, one with a credential, one that shows what
// its unit's sandbox lets it see, the image's delivery check, and the chalktest flavor's status
// hooks.
package fixture

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/hook/display"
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

type peekArgs struct {
	Path string `json:"path"`
}

// peekFacts are the entries of a directory, or why it could not be read, and the capability
// bounding set of the hook's process, as /proc/self/status gives it in hex.
type peekFacts struct {
	Entries            []string `json:"entries"`
	Error              string   `json:"error,omitempty"`
	CapabilityBounding string   `json:"capabilityBounding"`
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
		hook.Read("peek", func(_ context.Context, _ hook.Call, a peekArgs) hook.Result[peekFacts] {
			f := peekFacts{Entries: []string{}}
			entries, err := os.ReadDir(a.Path)
			if err != nil {
				f.Error = err.Error()
			}
			for _, e := range entries {
				f.Entries = append(f.Entries, e.Name())
			}
			if status, err := os.ReadFile("/proc/self/status"); err == nil {
				for line := range strings.Lines(string(status)) {
					if v, ok := strings.CutPrefix(line, "CapBnd:"); ok {
						f.CapabilityBounding = strings.TrimSpace(v)
					}
				}
			}
			return hook.OK(f, "%s holds %d entries", a.Path, len(f.Entries))
		}),
		hook.Read("token", func(_ context.Context, _ hook.Call, a tokenArgs) hook.Result[hook.None] {
			slog.Info("logging in")
			return hook.OK(hook.None{}, "logged in")
		}),
		hook.DeliveryCheck("check-delivery", checkDelivery, hook.Reasons("REFUSED")),
		hook.Read("status", func(_ context.Context, c hook.Call, _ hook.None) hook.Result[display.Status] {
			return hook.OK(Status(c.Self), "")
		}),
		hook.Read("status-admin", func(context.Context, hook.Call, hook.None) hook.Result[display.Status] {
			return hook.OK(display.Status{Blocks: []display.Block{{Line: "credentials: the fixture holds none"}}}, "")
		}),
	}
}

// RefusedMessage is the Greeting message the delivery check refuses.
const RefusedMessage = "refuse this delivery"

// BusyFile is the file whose presence makes the delivery check answer that the node is busy.
const BusyFile = "/run/chalktest-busy"

// checkDelivery refuses config whose Greeting's message is RefusedMessage and answers busy while
// BusyFile exists.
func checkDelivery(_ context.Context, _ hook.Call, d hook.Delivery) hook.Result[hook.DeliveryFacts] {
	if d.Config != nil {
		for _, doc := range d.Config.Documents {
			spec, _ := doc["spec"].(map[string]any)
			if doc["kind"] == "Greeting" && spec["message"] == RefusedMessage {
				return hook.Denied[hook.DeliveryFacts]("REFUSED", "the fixture refuses a Greeting of %q", RefusedMessage)
			}
		}
	}
	if _, err := os.Stat(BusyFile); err == nil {
		return hook.Retry[hook.DeliveryFacts](time.Second, "%s exists", BusyFile)
	}
	return hook.OK(hook.DeliveryFacts{}, "%s delivery checked", d.Phase)
}

// Status is the chalktest flavor's status of the node self: a line, and the fixture's hooks in a
// table.
func Status(self string) display.Status {
	return display.Status{Blocks: []display.Block{
		{Line: "fixture: answering on " + self},
		{Line: "hooks:", Table: &display.Table{
			Columns: []string{"HOOK", "EFFECT"},
			Rows:    [][]string{{"echo", "read"}, {"settle", "write"}, {"refuse", "read"}},
		}},
	}}
}
