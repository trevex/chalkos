// Command chalkctl installs and operates chalkos clusters.
package main

import (
	"context"
	"os"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl"
)

func main() {
	ctx, stop := chalkctl.NotifyContext(context.Background(), os.Stderr)
	status := chalkctl.Execute(ctx, chalkctl.New(chalkctl.Options{Args: os.Args[1:]}))
	stop()
	os.Exit(status)
}
