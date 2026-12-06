// Command chalkd is the chalkos node agent of an image without a flavor of its own; a flavor's
// program passes its plugin to daemon.Main.
package main

import "github.com/trevex/chalkos/pkg/chalkd/daemon"

func main() {
	daemon.Main(daemon.Options{})
}
