package repartdef

import (
	"maps"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/storage"
)

// labDefinitions are an image's definitions of the system region, as small as repart formats them.
var labDefinitions = map[string]string{
	"00-esp.conf":            "[Partition]\nType=esp\nFormat=vfat\nSizeMinBytes=260M\nSizeMaxBytes=260M\n",
	"10-store-verity-a.conf": "[Partition]\nType=usr-x86-64-verity\nSizeMinBytes=256K\nSizeMaxBytes=256K\n",
	"20-store-a.conf":        "[Partition]\nType=usr-x86-64\nSizeMinBytes=2M\nSizeMaxBytes=2M\n",
	"30-store-verity-b.conf": "[Partition]\nType=usr-x86-64-verity\nLabel=_empty\nSizeMinBytes=256K\nSizeMaxBytes=256K\n",
	"40-store-b.conf":        "[Partition]\nType=usr-x86-64\nLabel=_empty\nSizeMinBytes=2M\nSizeMaxBytes=2M\n",
	"50-state.conf":          "[Partition]\nType=" + storage.PartitionType("state") + "\nLabel=state\nFormat=ext4\nAddValidateFS=no\nEncrypt=tpm2\nSizeMinBytes=32M\nSizeMaxBytes=32M\n",
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{
		"4096": 4096, "256K": 256 << 10, "128M": 128 << 20, "3G": 3 << 30, "1T": 1 << 40,
		"512B": 512, "1.5G": 3 << 29, "1G 512M": 3 << 29, "1.25K": 1280, "2 M": 2 << 20, "1.5": 1, "0.0001K": 0,
	} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "-1M", "1Q", "M", "1M 1G", "1G1G", "1KB", ".5G", "20E", "1G "} {
		if _, err := parseSize(in); err == nil {
			t.Errorf("parseSize(%q) took it", in)
		}
	}
}

// TestParseLayoutRounds rounds sizes as repart does: SizeMinBytes up to a multiple of 4096 and
// SizeMaxBytes down, so a partition is fixed when both round to the same size.
func TestParseLayoutRounds(t *testing.T) {
	defs := func(store string) map[string]string {
		d := maps.Clone(labDefinitions)
		d["20-store-a.conf"] = "[Partition]\nType=usr-x86-64\n" + store
		return d
	}
	for _, tc := range []struct {
		store string
		size  int64
		want  string
	}{
		{"SizeMinBytes=2M\nSizeMaxBytes=2M\n", 2 << 20, ""},
		{"SizeMinBytes=2096000\nSizeMaxBytes=2M\n", 2 << 20, ""},
		{"SizeMinBytes=2096000\nSizeMaxBytes=2100000\n", 2 << 20, ""},
		{"SizeMinBytes=1M\nSizeMaxBytes=2M\n", 0, ""},
		{"SizeMinBytes=2097200\nSizeMaxBytes=2097200\n", 0, "SizeMinBytes rounds up to 2101248 bytes, beyond SizeMaxBytes, which rounds down to 2097152"},
	} {
		l, err := ParseLayout(defs(tc.store), "x86-64")
		if tc.want != "" {
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%q: %v, want %q", tc.store, err, tc.want)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if l[2].Size != tc.size {
			t.Errorf("%q fixes %d bytes, want %d", tc.store, l[2].Size, tc.size)
		}
	}
}

// TestSlotASizes gives the sizes slot A's definitions fix, not slot B's, and 0 for one left to
// the partition's content.
func TestSlotASizes(t *testing.T) {
	defs := map[string][]byte{}
	for name, text := range labDefinitions {
		defs[name] = []byte(text)
	}
	defs["40-store-b.conf"] = []byte("[Partition]\nType=usr-x86-64\nLabel=_empty\nSizeMinBytes=4M\nSizeMaxBytes=4M\n")
	defs["10-store-verity-a.conf"] = []byte("[Partition]\nType=usr-x86-64-verity\n")
	esp, tree, store, err := SlotASizes(defs, "x86-64")
	if err != nil {
		t.Fatal(err)
	}
	if esp != 260<<20 || tree != 0 || store != 2<<20 {
		t.Errorf("sizes = %d, %d, %d; want %d, 0, %d", esp, tree, store, 260<<20, 2<<20)
	}
}

// TestParseLayoutRefuses refuses definitions that lay out more or other partitions than an ESP,
// two store slots of the image's architecture and STATE, or that set any key the system region's
// own definitions do not, such as one that copies files or blocks from the installer onto the
// target disk.
func TestParseLayoutRefuses(t *testing.T) {
	state := labDefinitions["50-state.conf"]
	for name, tc := range map[string]struct {
		file, text, want string
	}{
		"CopyFiles":                {"50-state.conf", state + "CopyFiles=/etc:/etc\n", "50-state.conf sets CopyFiles"},
		"CopyBlocks":               {"20-store-a.conf", labDefinitions["20-store-a.conf"] + "CopyBlocks=/dev/vda\n", "20-store-a.conf sets CopyBlocks"},
		"MakeDirectories":          {"50-state.conf", state + "MakeDirectories=/x\n", "sets MakeDirectories"},
		"Subvolumes":               {"50-state.conf", state + "Subvolumes=/x\n", "sets Subvolumes"},
		"ExcludeFiles":             {"50-state.conf", state + "ExcludeFiles=/x\n", "sets ExcludeFiles"},
		"an unknown key":           {"00-esp.conf", labDefinitions["00-esp.conf"] + "Frobnicate=yes\n", "00-esp.conf sets Frobnicate"},
		"Encrypt on a store":       {"20-store-a.conf", labDefinitions["20-store-a.conf"] + "Encrypt=key-file\n", "sets Encrypt, which a definition of the system region's store partition may not"},
		"Format on a store":        {"20-store-a.conf", labDefinitions["20-store-a.conf"] + "Format=ext4\n", "sets Format"},
		"a key set twice":          {"20-store-a.conf", labDefinitions["20-store-a.conf"] + "SizeMaxBytes=3M\n", "sets SizeMaxBytes twice"},
		"another section":          {"50-state.conf", state + "[Other]\nCopyFiles=/etc\n", "has the section [Other]"},
		"a second [Partition]":     {"50-state.conf", state + "[Partition]\n", "has the section [Partition]"},
		"a key before the section": {"00-esp.conf", "Type=esp\n" + labDefinitions["00-esp.conf"], "sets Type outside the [Partition] section"},
		"a line without =":         {"00-esp.conf", labDefinitions["00-esp.conf"] + "CopyFiles\n", "is no key=value line"},
		"a continued line":         {"50-state.conf", state + "Label=state \\\n", "continues a line"},
		"another partition":        {"60-var.conf", "[Partition]\nType=" + storage.PartitionType("var") + "\nLabel=var\n", "the partition type"},
		"a third store slot":       {"60-store-c.conf", labDefinitions["20-store-a.conf"], "two store slots and STATE, and nothing else"},
		"stores of another arch":   {"20-store-a.conf", "[Partition]\nType=usr-arm64\nSizeMinBytes=2M\nSizeMaxBytes=2M\n", "none of the system region of an image for x86-64"},
		"STATE of another label":   {"50-state.conf", strings.Replace(state, "Label=state", "Label=other", 1), `does not label STATE "state"`},
		"STATE of another format":  {"50-state.conf", strings.Replace(state, "Format=ext4", "Format=btrfs", 1), "does not format STATE as ext4"},
	} {
		t.Run(name, func(t *testing.T) {
			defs := maps.Clone(labDefinitions)
			defs[tc.file] = tc.text
			if _, err := ParseLayout(defs, "x86-64"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("ParseLayout = %v, want %q", err, tc.want)
			}
		})
	}
}
