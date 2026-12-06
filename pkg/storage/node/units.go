package node

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/storage"
	"github.com/chalkos-dev/chalkos/pkg/storage/hostops"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// Units are the generator's output: unit files by name, the volume each unit belongs to, and
// the units each target wants.
type Units struct {
	files  map[string]string
	owners map[string]string
	wants  map[string][]string
}

// Generate builds units for every volume except VAR, which the initrd mounts: a cryptsetup
// service for encrypted volumes, and a mount or swap unit for formatted ones. Then it builds a
// bind mount for each of ExecPaths that no volume is mounted at. All are only wanted, so a
// missing disk fails its units without holding up the boot.
func (s *Storage) Generate(cryptsetup string) (Units, error) {
	units := Units{files: map[string]string{}, owners: map[string]string{}, wants: map[string][]string{}}
	mounted, err := s.volumeUnits(units, cryptsetup)
	if err != nil {
		return units, err
	}
	for _, path := range slices.Sorted(maps.Keys(s.ExecPaths)) {
		if !mounted[path] {
			units.write(escapePath(path)+".mount", "local-fs.target", execPathUnit(path, s.ExecPaths[path]))
		}
	}
	return units, nil
}

// volumeUnits adds the units of the volumes the recorded section holds, if any, and returns the
// mount points it wrote mount units for.
func (s *Storage) volumeUnits(units Units, cryptsetup string) (map[string]bool, error) {
	mounted := map[string]bool{}
	section, err := storage.ReadSection(s.SectionFile())
	if errors.Is(err, fs.ErrNotExist) {
		return mounted, nil
	}
	if err != nil {
		return nil, err
	}
	pins, err := storage.ReadPins(s.PinsFile())
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(section.Volumes))
	for name := range section.Volumes {
		if name != storage.VarVolume {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		v := section.Volumes[name]
		uuid := pins.Disks[v.Disk].Partitions[name]
		if uuid == "" {
			log.Printf("volume %s has no partition yet; no units written", name)
			continue
		}
		dev := storage.PartUUIDPath(uuid)
		// Another disk carrying a copy of the system disk has the same PARTUUIDs; only the
		// boot disk's partitions get these links.
		if v.Disk == storage.SystemDisk {
			dev = filepath.Join(s.BootPartitions, v.Label)
		}
		source, cryptUnit := dev, ""
		if v.Encryption == storage.EncryptionTPM2 {
			cryptUnit = "systemd-cryptsetup@" + strs.UnitEscape(name) + ".service"
			if err := units.add(name, cryptUnit, "cryptsetup.target", cryptsetupUnit(name, dev, cryptsetup, section.Fallback != storage.FallbackNone)); err != nil {
				return nil, err
			}
			source = hostops.Mapper(name)
		}
		switch {
		case v.Format == "swap":
			err = units.add(name, escapePath(source)+".swap", "swap.target", swapUnit(name, source, cryptUnit))
		case v.Format != "" && v.MountPoint != "":
			err = units.add(name, escapePath(v.MountPoint)+".mount", "local-fs.target", mountUnit(name, source, v, s.mountOptions(v), cryptUnit))
			mounted[v.MountPoint] = true
		}
		if err != nil {
			return nil, err
		}
	}
	return mounted, nil
}

// mountOptions are a volume's mount options: those of the exec path it is mounted at, or
// DataOptions, with exec in place of noexec when the volume asks for it.
func (s *Storage) mountOptions(v storage.Volume) string {
	if options, ok := s.ExecPaths[v.MountPoint]; ok {
		return options
	}
	if v.Exec {
		return "exec,nosuid,nodev"
	}
	return DataOptions
}

// add refuses a unit name another volume already uses: one unit would silently replace the
// other, such as two volumes with the same mount point.
func (u Units) add(volume, name, wantedBy, content string) error {
	if other, ok := u.owners[name]; ok {
		return fmt.Errorf("volumes %s and %s both need the unit %s", other, volume, name)
	}
	u.owners[name] = volume
	u.write(name, wantedBy, content)
	return nil
}

// write adds the unit, which the target wants.
func (u Units) write(name, wantedBy, content string) {
	u.files[name] = content
	u.wants[wantedBy] = append(u.wants[wantedBy], name)
}

func (u Units) Write(dir string) error {
	for name, content := range u.files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	for target, units := range u.wants {
		wantsDir := filepath.Join(dir, target+".wants")
		if err := os.MkdirAll(wantsDir, 0o755); err != nil {
			return err
		}
		for _, unit := range units {
			if err := os.Symlink("../"+unit, filepath.Join(wantsDir, unit)); err != nil {
				return err
			}
		}
	}
	return nil
}

const header = "# Written by chalkos-storage from /state/storage.\n"

func deviceUnit(path string) string { return escapePath(path) + ".device" }

// cryptsetupUnit unlocks a volume with its TPM2 key. It waits for tpm2.target, which systemd
// starts once a TPM the firmware reported is usable, but does not pull it in: on a node without
// a TPM that would wait for a device that never appears.
func cryptsetupUnit(name, dev, cryptsetup string, prompt bool) string {
	options := hostops.LUKSOptions{Prompt: prompt}.String()
	return header + fmt.Sprintf(`[Unit]
Description=Unlock chalkos volume %[1]s
DefaultDependencies=no
IgnoreOnIsolate=true
BindsTo=%[2]s
After=%[2]s cryptsetup-pre.target systemd-udevd-kernel.socket tpm2.target
Before=umount.target
Conflicts=umount.target

[Service]
Type=oneshot
RemainAfterExit=yes
TimeoutSec=infinity
KeyringMode=shared
OOMScoreAdjust=500
ExecStart=%[3]s attach '%[1]s' '%[4]s' '-' '%[5]s'
ExecStop=%[3]s detach '%[1]s'
`, name, deviceUnit(dev), cryptsetup, dev, options)
}

func requires(cryptUnit string) string {
	if cryptUnit == "" {
		return ""
	}
	return "Requires=" + cryptUnit + "\nAfter=" + cryptUnit + "\n"
}

func mountUnit(name, source string, v storage.Volume, options, cryptUnit string) string {
	return header + fmt.Sprintf(`[Unit]
Description=chalkos volume %s
After=local-fs-pre.target
%sWants=systemd-growfs@%s.service

[Mount]
What=%s
Where=%s
Type=%s
Options=nofail,%s
`, name, requires(cryptUnit), escapePath(v.MountPoint), source, v.MountPoint, v.Format, options)
}

// execPathUnit mounts path onto itself with options that allow running programs from it: a bind
// mount keeps the flags of the mount it comes from, such as VAR's noexec, until it is given its
// own. systemd orders it after the mounts of path's parent directories and creates path first.
func execPathUnit(path, options string) string {
	return header + fmt.Sprintf(`[Unit]
Description=Allow running programs from %[1]s

[Mount]
What=%[1]s
Where=%[1]s
Type=none
Options=bind,%[2]s
`, path, options)
}

func swapUnit(name, source, cryptUnit string) string {
	return header + fmt.Sprintf(`[Unit]
Description=chalkos swap volume %s
%s
[Swap]
What=%s
Options=nofail
`, name, requires(cryptUnit), source)
}

// Of returns the names of a volume's units, in the order they start.
func (u Units) Of(volume string) []string {
	var names []string
	for name, owner := range u.owners {
		if owner == volume {
			names = append(names, name)
		}
	}
	// The cryptsetup service comes before the mount or swap unit on it.
	slices.SortFunc(names, func(a, b string) int {
		ca, cb := strings.HasPrefix(a, "systemd-cryptsetup@"), strings.HasPrefix(b, "systemd-cryptsetup@")
		if ca != cb {
			if ca {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	return names
}
