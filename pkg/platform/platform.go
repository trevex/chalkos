// Package platform tells chalkd whether its image runs on the container platform, whose kernel is
// its host's, and where it keeps what a node reads from its own kernel: the store it runs and the
// ID of its boot.
package platform

import "os"

const (
	// Cmdline names the store the image runs, as usrhash= of a node's kernel command line does:
	// a container's /proc/cmdline is its host's. The image's build writes it; its presence marks
	// the platform.
	Cmdline = "/etc/chalkos/cmdline"
	// BootID is the ID of the container's start, which container-init writes: the kernel's
	// boot_id is the host's, the same across the container's starts.
	BootID = "/run/chalkos/boot-id"
)

// Container reports whether the image runs on the container platform.
func Container() bool { return exists(Cmdline) }

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
