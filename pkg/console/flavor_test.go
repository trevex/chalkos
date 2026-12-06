package console_test

import (
	"errors"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/console"
	"github.com/chalkos-dev/chalkos/pkg/console/consoletest"
)

// The flavor's tab shows the blocks of its status hooks, status.admin's too, as chalkctl status
// prints them.
func TestFlavor(t *testing.T) {
	tm := consoletest.Start(t, console.New(consoletest.Flavored(), consoletest.Options()))
	consoletest.WaitFor(t, tm, "5 chalktest")
	consoletest.Press(tm, "5")
	consoletest.WaitFor(t, tm, "credentials: the fixture holds none")
	consoletest.Snapshot(t, tm)
}

// A status hook that fails shows why, and an image without a status hook says so.
func TestFlavorProblems(t *testing.T) {
	c := consoletest.Flavored()
	c.HookErrs = map[string]error{"status-admin": errors.New("the hook failed")}
	tm := consoletest.Start(t, console.New(c, consoletest.Options()))
	consoletest.WaitFor(t, tm, "5 chalktest")
	consoletest.Press(tm, "5")
	consoletest.WaitFor(t, tm, "status hooks: the hook failed")

	c = consoletest.Flavored()
	c.ContractResp.Orchestration = []byte(`{"flavor": "chalktest"}`)
	tm = consoletest.Start(t, console.New(c, consoletest.Options()))
	consoletest.WaitFor(t, tm, "5 chalktest")
	consoletest.Press(tm, "5")
	consoletest.WaitFor(t, tm, "The chalktest flavor reports no status")
}
