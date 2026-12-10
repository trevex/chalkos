// Package repartdef reads the systemd-repart definitions of an image's system region: the ESP,
// the hash tree and data partitions of two store slots, and STATE. An install checks them before
// it writes a disk, and a pull lays out slot A by them.
package repartdef

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/arch"
	"github.com/chalkos-dev/chalkos/pkg/storage"
	"github.com/chalkos-dev/chalkos/pkg/storage/gpt"
)

// StateLabel is the label of STATE.
const StateLabel = "state"

// definitionKeys are the keys of repart's [Partition] section a definition of the system region
// may set, by the kind of partition: what chalkos's definitions set, and AddValidateFS on STATE.
// repart runs as root on the installer, so any key not listed, such as one that copies files or
// blocks from the host or makes directories, is refused. Encrypt on STATE is replaced with the
// node's policy.
var definitionKeys = map[string]map[string]bool{
	"esp":   {"Type": true, "Label": true, "Format": true, "SizeMinBytes": true, "SizeMaxBytes": true},
	"store": {"Type": true, "Label": true, "SizeMinBytes": true, "SizeMaxBytes": true},
	"state": {"Type": true, "Label": true, "Format": true, "Encrypt": true, "AddValidateFS": true, "SizeMinBytes": true, "SizeMaxBytes": true},
}

// Partition is a partition of the system region as a repart definition describes it.
type Partition struct {
	// File is the definition's file name, and Type the partition's GPT type.
	File, Type, Label, Format string
	// Size is the partition's size in bytes when the definition fixes it, and 0 otherwise.
	Size int64
	// MaxSize is the most bytes the definition gives the partition, and 0 when it sets no limit.
	MaxSize int64
}

// Layout is the system region the image's definitions lay out, in their order: the ESP, store
// slots A and B, and STATE.
type Layout []Partition

// ParseLayout reads the image's definitions of the system region and checks that they lay out
// exactly what an install writes: an ESP formatted as vfat, the data and hash tree partitions of
// two store slots for arch, and STATE formatted as ext4, each with no keys but those
// definitionKeys allows.
func ParseLayout(defs map[string]string, archName string) (Layout, error) {
	var l Layout
	for _, name := range slices.Sorted(maps.Keys(defs)) {
		d, err := ParseDefinition(name, defs[name])
		if err != nil {
			return nil, err
		}
		l = append(l, d)
	}
	a, ok := arch.ByName(archName)
	if !ok {
		return nil, fmt.Errorf("chalkos builds no images for the architecture %q", archName)
	}
	count := map[string]int{}
	for _, d := range l {
		switch d.Type {
		case gpt.TypeESP, a.Usr, a.UsrVerity, storage.PartitionType(StateLabel):
			count[d.Type]++
		default:
			return nil, fmt.Errorf("%s defines a partition of the type %s, which is none of the system region of an image for %s", d.File, d.Type, archName)
		}
	}
	if len(l) != 6 || count[gpt.TypeESP] != 1 || count[a.Usr] != 2 || count[a.UsrVerity] != 2 || count[storage.PartitionType(StateLabel)] != 1 {
		return nil, errors.New("the image's definitions do not lay out an ESP, two store slots and STATE, and nothing else")
	}
	return l, nil
}

// SlotASizes reads the image's definitions of the system region, by file name, as an install
// checks them, and returns the sizes they fix for the ESP and for slot A's hash tree and store
// partitions: 0 for a size they leave to the partition's content.
func SlotASizes(defs map[string][]byte, archName string) (esp, hashTree, store int64, err error) {
	texts := map[string]string{}
	for name, data := range defs {
		texts[name] = string(data)
	}
	l, err := ParseLayout(texts, archName)
	if err != nil {
		return 0, 0, 0, err
	}
	// ParseLayout checked that the ESP and both slots are there; slot A's partitions come first.
	for i := len(l) - 1; i >= 0; i-- {
		switch _, verity, ok := arch.ByStoreType(l[i].Type); {
		case l[i].Type == gpt.TypeESP:
			esp = l[i].Size
		case ok && verity:
			hashTree = l[i].Size
		case ok:
			store = l[i].Size
		}
	}
	return esp, hashTree, store, nil
}

// repartType is the GPT partition type of a name repart's Type= takes that the system region
// uses, the ESP's or a store slot's partition's, and typ itself for any other.
func repartType(typ string) string {
	if typ == "esp" {
		return gpt.TypeESP
	}
	a, verity, ok := arch.ByRepartType(typ)
	switch {
	case ok && verity:
		return a.UsrVerity
	case ok:
		return a.Usr
	}
	return typ
}

// ParseDefinition reads one definition of the system region, which must hold a [Partition]
// section alone, of an ESP, a store slot's partition or STATE, with no keys but those
// definitionKeys allows for it, each once.
func ParseDefinition(name, text string) (Partition, error) {
	if strings.ContainsRune(name, '/') || !strings.HasSuffix(name, ".conf") {
		return Partition{}, fmt.Errorf("invalid definition file name %q", name)
	}
	d := Partition{File: name}
	values := map[string]string{}
	var keys []string
	section := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";"):
			continue
		case strings.HasSuffix(line, "\\"):
			return Partition{}, fmt.Errorf("%s continues a line, which a definition of the system region does not", name)
		case line == "[Partition]" && !section:
			section = true
			continue
		case strings.HasPrefix(line, "["):
			return Partition{}, fmt.Errorf("%s has the section %s; a definition of the system region holds one [Partition] section alone", name, line)
		}
		k, v, ok := strings.Cut(line, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch {
		case !ok:
			return Partition{}, fmt.Errorf("%s: %q is no key=value line", name, line)
		case !section:
			return Partition{}, fmt.Errorf("%s sets %s outside the [Partition] section", name, k)
		}
		if _, ok := values[k]; ok {
			return Partition{}, fmt.Errorf("%s sets %s twice", name, k)
		}
		values[k] = v
		keys = append(keys, k)
	}
	typ := repartType(strings.ToLower(values["Type"]))
	var kind string
	switch typ {
	case "":
		return Partition{}, fmt.Errorf("%s defines no partition type", name)
	case gpt.TypeESP:
		kind = "esp"
	case storage.PartitionType(StateLabel):
		kind = "state"
	default:
		if _, _, ok := arch.ByStoreType(typ); !ok {
			return Partition{}, fmt.Errorf("%s: the partition type %q is none of the system region", name, values["Type"])
		}
		kind = "store"
	}
	for _, k := range keys {
		if !definitionKeys[kind][k] {
			return Partition{}, fmt.Errorf("%s sets %s, which a definition of the system region's %s partition may not", name, k, kind)
		}
	}
	d.Type, d.Label, d.Format = typ, values["Label"], values["Format"]
	switch {
	case kind == "esp" && d.Format != "vfat":
		return Partition{}, fmt.Errorf("%s does not format the ESP as vfat", name)
	case kind == "state" && d.Label != StateLabel:
		return Partition{}, fmt.Errorf("%s does not label STATE %q", name, StateLabel)
	case kind == "state" && d.Format != "ext4":
		return Partition{}, fmt.Errorf("%s does not format STATE as ext4", name)
	}
	var minSize, maxSize int64
	for _, s := range []struct {
		key  string
		size *int64
	}{{"SizeMinBytes", &minSize}, {"SizeMaxBytes", &maxSize}} {
		v, ok := values[s.key]
		if !ok {
			continue
		}
		var err error
		if *s.size, err = parseSize(v); err != nil {
			return Partition{}, fmt.Errorf("%s: %s: %w", name, s.key, err)
		}
	}
	// repart rounds the minimum up to a multiple of 4096 and the maximum down.
	minSize = (minSize + grain - 1) / grain * grain
	maxSize = maxSize / grain * grain
	if minSize > 0 && maxSize > 0 && minSize > maxSize {
		return Partition{}, fmt.Errorf("%s: SizeMinBytes rounds up to %d bytes, beyond SizeMaxBytes, which rounds down to %d; repart refuses it", name, minSize, maxSize)
	}
	d.MaxSize = maxSize
	if minSize > 0 && minSize == maxSize {
		d.Size = minSize
	}
	return d, nil
}

// grain is what repart rounds partition sizes to.
const grain = 4096

// sizeUnits are the units repart's sizes take, largest first, as systemd's parse_size reads them
// to the base of 1024; a number without one counts bytes.
var sizeUnits = []struct {
	suffix string
	factor uint64
}{{"E", 1 << 60}, {"P", 1 << 50}, {"T", 1 << 40}, {"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10}, {"B", 1}, {"", 1}}

// parseSize reads a size as repart does: one or more numbers, each with an optional fraction
// and a unit smaller than the one before, such as 4096, 1.5G, 512B or 1G 512M.
func parseSize(s string) (int64, error) {
	bad := fmt.Errorf("%q is not a size", s)
	var total uint64
	rest, next := s, 0
	for {
		rest = strings.TrimLeft(rest, " \t\n\r")
		rest = strings.TrimPrefix(rest, "+")
		digits := len(rest) - len(strings.TrimLeft(rest, "0123456789"))
		if digits == 0 {
			return 0, bad
		}
		n, err := strconv.ParseUint(rest[:digits], 10, 64)
		if err != nil {
			return 0, bad
		}
		rest = rest[digits:]
		var frac float64
		if after, ok := strings.CutPrefix(rest, "."); ok {
			rest = after
			digits := len(rest) - len(strings.TrimLeft(rest, "0123456789"))
			if digits > 0 {
				f, err := strconv.ParseUint(rest[:digits], 10, 64)
				if err != nil {
					return 0, bad
				}
				frac = float64(f) / math.Pow10(digits)
				rest = rest[digits:]
			}
		}
		rest = strings.TrimLeft(rest, " \t\n\r")
		unit := next
		for unit < len(sizeUnits) && !strings.HasPrefix(rest, sizeUnits[unit].suffix) {
			unit++
		}
		if unit == len(sizeUnits) {
			return 0, bad
		}
		factor := sizeUnits[unit].factor
		if n >= math.MaxInt64/factor {
			return 0, bad
		}
		part := n*factor + uint64(frac*float64(factor))
		if total > math.MaxInt64-part {
			return 0, bad
		}
		total += part
		rest = rest[len(sizeUnits[unit].suffix):]
		next = unit + 1
		if rest == "" {
			return int64(total), nil
		}
	}
}
