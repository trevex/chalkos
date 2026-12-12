package chalkd

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/chalkd/rpc"
	"github.com/chalkos-dev/chalkos/pkg/platform"
	"github.com/chalkos-dev/chalkos/pkg/reason"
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

// containerRefusals are the procedures chalkd refuses on the container platform, where
// Server.Container is set: a container runs on its host's kernel and has no disk, firmware, boot
// loader or reboot of its own. Each has what it does, in a few words, and what to do instead where
// there is something.
var containerRefusals = map[string]struct{ what, instead string }{
	nodev1connect.NodeServiceInstallProcedure:           {"install", "write the node's state with chalkctl node state"},
	nodev1connect.NodeServiceUpgradeProcedure:           {"upgrade", "run the new image's container from a new chalkctl node state instead"},
	nodev1connect.NodeServiceActivateImageProcedure:     {"image activation", "run the new image's container from a new chalkctl node state instead"},
	nodev1connect.NodeServiceDeactivateImageProcedure:   {"image deactivation", ""},
	nodev1connect.NodeServiceRollbackImageProcedure:     {"image rollback", "run the previous image's container instead"},
	nodev1connect.NodeServiceRebootProcedure:            {"reboot", "restart the container instead"},
	nodev1connect.NodeServiceEnrollSecureBootProcedure:  {"Secure Boot enrolment", ""},
	nodev1connect.NodeServiceSecureBootDriversProcedure: {"Secure Boot", ""},
	nodev1connect.NodeServiceResetVolumeProcedure:       {"volume reset", ""},
	nodev1connect.NodeServiceDisksProcedure:             {"disk listing", ""},
}

// refuseOnContainer refuses a call of the procedure a container cannot serve.
func (s *Server) refuseOnContainer(procedure string) error {
	r, ok := containerRefusals[procedure]
	if !s.Container || !ok {
		return nil
	}
	hint := ""
	if r.instead != "" {
		hint = ": " + r.instead
	}
	return rpc.Reasonf(connect.CodeFailedPrecondition, reason.UnsupportedOnPlatform, "%s is unsupported on the container platform%s", r.what, hint)
}

// started is when the container started; the zero time off the container platform.
func (s *Server) started() time.Time { return containerStarted(s.Container, s.Paths.BootID) }

// containerStarted is when the container started, as container-init wrote its boot ID at bootID;
// the zero time off the container platform or without a boot ID.
func containerStarted(container bool, bootID string) time.Time {
	if !container {
		return time.Time{}
	}
	fi, err := os.Stat(bootID)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// thisBoot are journalctl's arguments that select the boot the node runs: --boot, or since the
// container started on the container platform, whose journal keys every start by the host's boot
// ID. started is containerStarted's.
func thisBoot(started time.Time) []string {
	if started.IsZero() {
		return []string{"--boot"}
	}
	return []string{fmt.Sprintf("--since=@%d.%06d", started.Unix(), started.Nanosecond()/1000)}
}
