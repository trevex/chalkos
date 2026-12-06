// Command chalkos-storage creates, unlocks and mounts the volumes of a chalkos node. In the
// initrd it opens STATE, then creates the volumes the node's storage section defines and opens
// VAR; as a systemd generator it writes units for the remaining volumes.
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/chalkos-dev/chalkos/pkg/storage/node"
)

const usage = `usage: chalkos-storage <mode>

modes:
  state                                 unlock STATE and mount it at /sysroot/state (initrd)
  initrd                                create volumes, pin disks, and mount VAR at /sysroot/var (initrd)
  generate [flags] NORMAL [EARLY LATE]  write units for the remaining volumes (systemd generator)
  facts disks|fallback                  print a fact the storage kinds' rules read, for the
                                        input of a command fact on standard input`

func main() {
	log.SetFlags(0)
	log.SetPrefix("chalkos-storage: ")
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	ctx := context.Background()
	var err error
	switch os.Args[1] {
	case "state":
		err = node.Default().OpenState(ctx)
	case "initrd":
		err = node.Default().SetUp(ctx)
	case "generate":
		err = runGenerate(os.Args[2:])
	case "facts":
		err = runFacts(os.Args[2:], os.Stdin, os.Stdout)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
