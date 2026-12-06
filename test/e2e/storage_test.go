package e2e

import (
	"os"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/lab"
)

// TestStorageVolumes boots the test image with a second disk, installs it in place and checks
// each volume of its layout, then resets the VM and checks every volume unlocks and mounts again
// with its data.
func TestStorageVolumes(t *testing.T) {
	requireEnv(t, append([]string{"CHALKLAB_OVMF_CODE", "CHALKLAB_OVMF_VARS", "CHALKLAB_IMAGE_DIR"}, chalkdEnv...)...)
	dir := vmDir(t)
	system := prepareDisk(t, dir, diskOpts{})
	data := prepareDataDisk(t, dir)
	n := startNode(t, lab.VMConfig{Dir: dir, FirmwareVars: os.Getenv("CHALKLAB_OVMF_VARS"), Disks: []lab.VMDisk{system, data}})
	vm := n.VM

	readFacts(t, vm, 5*time.Minute)
	installInPlace(t, n, "chalklab-storage")
	first := readFacts(t, vm, 5*time.Minute)
	assertFacts(t, first, map[string]string{
		// var.size limits VAR, which stays encrypted with TPM2.
		"var_fstype": "ext4",
		"var_tpm2":   "1",
		"var_size":   "2147483648",
		"var_disk":   "vda",
		"var_boots":  "1",
		// An encrypted, mounted volume on the second disk.
		"data_fstype": "xfs",
		"data_tpm2":   "1",
		"data_disk":   "vdb",
		"data_boots":  "1",
		// An unencrypted volume on the system disk.
		"plain_fstype": "ext4",
		"plain_tpm2":   "0",
		"plain_disk":   "vda",
		"plain_size":   "268435456",
		"plain_boots":  "1",
		// A raw block device: unlocked, not mounted.
		"raw_tpm2":    "1",
		"raw_block":   "1",
		"raw_mounted": "0",
		// No writable file system lets a file run as a program, take set-user-ID effect or open
		// as a device; /dev holds the devices.
		"root_flags":   "nodev,noexec,nosuid",
		"run_flags":    "nodev,noexec,nosuid",
		"devshm_flags": "nodev,noexec,nosuid",
		"dev_flags":    "noexec,nosuid",
		"state_flags":  "nodev,noexec,nosuid",
		"var_flags":    "nodev,noexec,nosuid",
		"data_flags":   "nodev,noexec,nosuid",
		"plain_flags":  "nodev,noexec,nosuid",
	})

	if err := vm.Reset(); err != nil {
		t.Fatal(err)
	}
	second := readFacts(t, vm, 5*time.Minute)
	assertFacts(t, second, map[string]string{
		"state_boots": "3",
		"var_boots":   "2",
		"data_boots":  "2",
		"plain_boots": "2",
		"raw_block":   "1",
		"raw_mounted": "0",
	})
}
