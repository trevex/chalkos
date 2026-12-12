package containerinit

import (
	"slices"

	"golang.org/x/sys/unix"

	"github.com/chalkos-dev/chalkos/pkg/storage"
)

// mount is one of container-init's mounts: of a source at a target with flags.
type mount struct {
	source, target string
	flags          uintptr
}

// hardened are the flags container-init's remounts keep: the kernel refuses a remount in a user
// namespace that drops those the runtime set.
const hardened = unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC

// mounts are container-init's mounts, in order.
//   - A writable /sys tells networkd that udev runs, and it would wait for udev forever. A cgroup
//     the runtime mounts read-only is the container's own: systemd needs it writable.
//   - A privileged container's /proc/sys is the host's, and a global sysctl a unit writes, such as
//     systemd's kernel.core_pattern, changes the host: /proc/sys is read-only but for net, the
//     container's network namespace's. net's bind comes second, or the bind of /proc/sys hides it.
//     The host's SysRq trigger, interrupts, buses and file systems in /proc are read-only too, as
//     Docker leaves them in an unprivileged container.
//   - Programs run from the store alone, as on a node: STATE and VAR, which the runtime mounts
//     exec, are noexec.
//   - The node's machine ID on STATE is /etc/machine-id, read-only as the image's root.
//   - systemd needs / shared for the mounts of its units.
var mounts = slices.Concat(
	[]mount{
		{"", "/sys", unix.MS_REMOUNT | unix.MS_RDONLY | hardened},
		{"", "/sys/fs/cgroup", unix.MS_REMOUNT | hardened},
	},
	bind("/proc/sys", unix.MS_RDONLY),
	bind("/proc/sys/net", 0),
	bind("/proc/sysrq-trigger", unix.MS_RDONLY),
	bind("/proc/irq", unix.MS_RDONLY),
	bind("/proc/bus", unix.MS_RDONLY),
	bind("/proc/fs", unix.MS_RDONLY),
	[]mount{
		{"", storage.StateDir, unix.MS_BIND | unix.MS_REMOUNT | hardened},
		{machineIDFile, "/etc/machine-id", unix.MS_BIND},
		{"", "/etc/machine-id", unix.MS_BIND | unix.MS_REMOUNT | hardened | unix.MS_RDONLY},
		{"", "/var", unix.MS_BIND | unix.MS_REMOUNT | hardened},
		{"", "/", unix.MS_REC | unix.MS_SHARED},
	},
)

// bind binds path onto itself and remounts the bind with flags.
func bind(path string, flags uintptr) []mount {
	return []mount{{path, path, unix.MS_BIND}, {"", path, unix.MS_BIND | unix.MS_REMOUNT | hardened | flags}}
}
