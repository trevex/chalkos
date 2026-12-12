package chalkd

import (
	"path/filepath"

	"github.com/chalkos-dev/chalkos/pkg/platform"
)

// containerPathsUnder are PathsUnder(root) in a container of the container platform: the image
// names its store in platform.Cmdline, each start of the container has the boot ID container-init
// writes, and the host's firmware variables, TPMs, measurements and security file system stay out
// of reach.
func containerPathsUnder(root string) Paths {
	p := PathsUnder(root)
	absent := filepath.Join(root, "nonexistent")
	p.Cmdline, p.BootID = filepath.Join(root, platform.Cmdline), filepath.Join(root, platform.BootID)
	p.EFIVars, p.TPM, p.SecurityFS = filepath.Join(absent, "efivars"), filepath.Join(absent, "tpm"), filepath.Join(absent, "securityfs")
	p.EventLog = filepath.Join(absent, "event-log")
	return p
}
