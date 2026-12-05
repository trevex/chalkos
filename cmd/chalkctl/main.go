// Command chalkctl installs and operates chalkos clusters.
package main

import (
	"context"
	"os"

	"github.com/trevex/chalkos/pkg/chalkctl"
	"github.com/trevex/chalkos/pkg/chalkctl/flavors"
)

func main() {
	ctx, stop := chalkctl.NotifyContext(context.Background(), os.Stderr)
	status := chalkctl.Execute(ctx, chalkctl.New(chalkctl.Options{Flavors: flavors.Builtin(), Args: os.Args[1:]}))
	stop()
	os.Exit(status)
}
