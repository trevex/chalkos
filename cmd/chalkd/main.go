// Command chalkd is the chalkos node agent, built with chalkos's flavors.
package main

import (
	"github.com/trevex/chalkos/pkg/chalkd/daemon"
	"github.com/trevex/chalkos/pkg/chalkd/flavors"
)

func main() {
	daemon.Main(daemon.Options{Flavors: flavors.Builtin()})
}
