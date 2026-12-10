package install

import (
	"os"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/arch"
	"github.com/chalkos-dev/chalkos/pkg/repartdef"
	"github.com/chalkos-dev/chalkos/pkg/storage"
	"github.com/chalkos-dev/chalkos/pkg/storage/gpt"
)

// x86 is the architecture of the lab's images.
var x86, _ = arch.ByName("x86-64")

// TestLayoutCheck compares tables against the lab's definitions: the image's partitions in order,
// counted in the disk's sectors, then only volumes of the system disk.
func TestLayoutCheck(t *testing.T) {
	l, err := repartdef.ParseLayout(labDefinitions, "x86-64")
	if err != nil {
		t.Fatal(err)
	}
	section := testSection(storage.EncryptionNone, storage.FallbackNone, "/dev/vdb")
	region := func(sector int64) []gpt.Partition {
		return []gpt.Partition{
			{Number: 1, Type: gpt.TypeESP, Size: 260 << 20 / sector},
			{Number: 2, Type: x86.UsrVerity, Name: "store-verity_3fa93fa93fa93fa9", Size: 256 << 10 / sector},
			{Number: 3, Type: x86.Usr, Name: "store_3fa93fa93fa93fa9", Size: 2 << 20 / sector},
			{Number: 4, Type: x86.UsrVerity, Name: "_empty", Size: 256 << 10 / sector},
			{Number: 5, Type: x86.Usr, Name: "_empty", Size: 2 << 20 / sector},
			{Number: 6, Type: stateType, Name: "state", Size: 32 << 20 / sector},
		}
	}
	table := func(sector int64, edit func([]gpt.Partition) []gpt.Partition) partitionTable {
		parts := region(sector)
		if edit != nil {
			parts = edit(parts)
		}
		for n := range parts {
			parts[n].SectorSize = sector
		}
		return partitionTable{Partitions: parts}
	}
	for _, tc := range []struct {
		name   string
		sector int64
		edit   func([]gpt.Partition) []gpt.Partition
		want   string
	}{
		{"the region", 512, nil, ""},
		{"the region on a 4Kn disk", 4096, nil, ""},
		{"with VAR", 512, func(p []gpt.Partition) []gpt.Partition {
			return append(p, gpt.Partition{Number: 7, Type: varType, Name: "var", Size: 1000})
		}, ""},
		{"with another partition", 512, func(p []gpt.Partition) []gpt.Partition {
			return append(p, gpt.Partition{Number: 7, Type: "0fc63daf-8483-4772-8e79-3d69d8477de4", Name: "data", Size: 1000})
		}, "partition 7 (type 0fc63daf-8483-4772-8e79-3d69d8477de4, label \"data\") is no volume"},
		{"without STATE", 512, func(p []gpt.Partition) []gpt.Partition { return p[:5] }, "fewer partitions than the image's 6"},
		{"slot B labelled", 512, func(p []gpt.Partition) []gpt.Partition { p[3].Name = "store-verity_81bd02c4a9e1aa00"; return p }, "not labelled \"_empty\""},
		{"a larger slot", 512, func(p []gpt.Partition) []gpt.Partition { p[2].Size *= 2; return p }, "has 4194304 bytes, not the 2097152"},
		{"the slots swapped", 512, func(p []gpt.Partition) []gpt.Partition { p[1], p[2] = p[2], p[1]; return p }, "is not of the type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkLayout(l, table(tc.sector, tc.edit), section)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("check = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestParseLayoutTakesTheImageDefinitions takes the definitions the test image ships as they
// are, as chalkos builds them for every image, and writes them with STATE's encryption.
func TestParseLayoutTakesTheImageDefinitions(t *testing.T) {
	dir := os.Getenv("CHALKOS_TEST_IMAGE_DEFINITIONS")
	if dir == "" {
		t.Skip("CHALKOS_TEST_IMAGE_DEFINITIONS not set")
	}
	defs, err := readDefinitions(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repartdef.ParseLayout(defs, "x86-64"); err != nil {
		t.Fatal(err)
	}
	if err := writeDefinitions(t.TempDir(), defs, storage.EncryptionTPM2); err != nil {
		t.Fatal(err)
	}
}

// TestWriteDefinitionsRefuses refuses a definition with a key it may not set, before it writes any.
func TestWriteDefinitionsRefuses(t *testing.T) {
	state := labDefinitions["50-state.conf"]
	if err := writeDefinitions(t.TempDir(), map[string]string{"50-state.conf": state + "CopyFiles=/etc:/etc\n"}, storage.EncryptionNone); err == nil || !strings.Contains(err.Error(), "sets CopyFiles") {
		t.Errorf("writeDefinitions = %v, want CopyFiles refused", err)
	}
}
