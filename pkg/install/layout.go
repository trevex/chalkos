package install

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
	"github.com/chalkos-dev/chalkos/pkg/upgrade"
)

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

// definedPartition is a partition of the system region as a repart definition describes it.
type definedPartition struct {
	file, typ, label, format string
	// size is the partition's size in bytes when the definition fixes it, and 0 otherwise.
	size int64
	// maxSize is the most bytes the definition gives the partition, and 0 when it sets no limit.
	maxSize int64
}

// layout is the system region the image's definitions lay out, in their order: the ESP, store
// slots A and B, and STATE.
type layout []definedPartition

// parseLayout reads the image's definitions of the system region and checks that they lay out
// exactly what an install writes: an ESP formatted as vfat, the data and hash tree partitions of
// two store slots for arch, and STATE formatted as ext4, each with no keys but those
// definitionKeys allows.
func parseLayout(defs map[string]string, archName string) (layout, error) {
	var l layout
	for _, name := range slices.Sorted(maps.Keys(defs)) {
		d, err := parseDefinition(name, defs[name])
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
		switch d.typ {
		case gpt.TypeESP, a.Usr, a.UsrVerity, storage.PartitionType(stateLabel):
			count[d.typ]++
		default:
			return nil, fmt.Errorf("%s defines a partition of the type %s, which is none of the system region of an image for %s", d.file, d.typ, archName)
		}
	}
	if len(l) != 6 || count[gpt.TypeESP] != 1 || count[a.Usr] != 2 || count[a.UsrVerity] != 2 || count[storage.PartitionType(stateLabel)] != 1 {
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
	l, err := parseLayout(texts, archName)
	if err != nil {
		return 0, 0, 0, err
	}
	// parseLayout checked that the ESP and both slots are there; slot A's partitions come first.
	for i := len(l) - 1; i >= 0; i-- {
		switch _, verity, ok := arch.ByStoreType(l[i].typ); {
		case l[i].typ == gpt.TypeESP:
			esp = l[i].size
		case ok && verity:
			hashTree = l[i].size
		case ok:
			store = l[i].size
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

// parseDefinition reads one definition of the system region, which must hold a [Partition]
// section alone, of an ESP, a store slot's partition or STATE, with no keys but those
// definitionKeys allows for it, each once.
func parseDefinition(name, text string) (definedPartition, error) {
	if strings.ContainsRune(name, '/') || !strings.HasSuffix(name, ".conf") {
		return definedPartition{}, fmt.Errorf("invalid definition file name %q", name)
	}
	d := definedPartition{file: name}
	values := map[string]string{}
	var keys []string
	section := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";"):
			continue
		case strings.HasSuffix(line, "\\"):
			return definedPartition{}, fmt.Errorf("%s continues a line, which a definition of the system region does not", name)
		case line == "[Partition]" && !section:
			section = true
			continue
		case strings.HasPrefix(line, "["):
			return definedPartition{}, fmt.Errorf("%s has the section %s; a definition of the system region holds one [Partition] section alone", name, line)
		}
		k, v, ok := strings.Cut(line, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch {
		case !ok:
			return definedPartition{}, fmt.Errorf("%s: %q is no key=value line", name, line)
		case !section:
			return definedPartition{}, fmt.Errorf("%s sets %s outside the [Partition] section", name, k)
		}
		if _, ok := values[k]; ok {
			return definedPartition{}, fmt.Errorf("%s sets %s twice", name, k)
		}
		values[k] = v
		keys = append(keys, k)
	}
	typ := repartType(strings.ToLower(values["Type"]))
	var kind string
	switch typ {
	case "":
		return definedPartition{}, fmt.Errorf("%s defines no partition type", name)
	case gpt.TypeESP:
		kind = "esp"
	case storage.PartitionType(stateLabel):
		kind = "state"
	default:
		if _, _, ok := arch.ByStoreType(typ); !ok {
			return definedPartition{}, fmt.Errorf("%s: the partition type %q is none of the system region", name, values["Type"])
		}
		kind = "store"
	}
	for _, k := range keys {
		if !definitionKeys[kind][k] {
			return definedPartition{}, fmt.Errorf("%s sets %s, which a definition of the system region's %s partition may not", name, k, kind)
		}
	}
	d.typ, d.label, d.format = typ, values["Label"], values["Format"]
	switch {
	case kind == "esp" && d.format != "vfat":
		return definedPartition{}, fmt.Errorf("%s does not format the ESP as vfat", name)
	case kind == "state" && d.label != stateLabel:
		return definedPartition{}, fmt.Errorf("%s does not label STATE %q", name, stateLabel)
	case kind == "state" && d.format != "ext4":
		return definedPartition{}, fmt.Errorf("%s does not format STATE as ext4", name)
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
			return definedPartition{}, fmt.Errorf("%s: %s: %w", name, s.key, err)
		}
	}
	// repart rounds the minimum up to a multiple of 4096 and the maximum down.
	minSize = (minSize + grain - 1) / grain * grain
	maxSize = maxSize / grain * grain
	if minSize > 0 && maxSize > 0 && minSize > maxSize {
		return definedPartition{}, fmt.Errorf("%s: SizeMinBytes rounds up to %d bytes, beyond SizeMaxBytes, which rounds down to %d; repart refuses it", name, minSize, maxSize)
	}
	d.maxSize = maxSize
	if minSize > 0 && minSize == maxSize {
		d.size = minSize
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

// check reports how the disk's partitions differ from those the layout and the node's system
// disk volumes make: first the layout's partitions, of their types and order, with their labels
// and sizes where the definitions set them, then nothing but volumes of the system disk, which
// installing creates once STATE is open.
func (l layout) check(t partitionTable, section storage.Section) error {
	if len(t.Partitions) < len(l) {
		return fmt.Errorf("it carries %s, fewer partitions than the image's %d", describeAll(t.Partitions), len(l))
	}
	for n, d := range l {
		p := t.Partitions[n]
		switch {
		case p.Type != d.typ:
			return fmt.Errorf("its partition %d (%s) is not of the type %s that %s gives", p.Number, describe(p), d.typ, d.file)
		case d.label != "" && p.Name != d.label:
			return fmt.Errorf("its partition %d (%s) is not labelled %q as %s says", p.Number, describe(p), d.label, d.file)
		case d.size != 0 && p.Bytes() != d.size:
			return fmt.Errorf("its partition %d (%s) has %d bytes, not the %d of %s", p.Number, describe(p), p.Bytes(), d.size, d.file)
		}
	}
	volumes := map[string]bool{}
	for _, v := range section.Volumes {
		if v.Disk == storage.SystemDisk {
			volumes[v.Label] = true
		}
	}
	for _, p := range t.Partitions[len(l):] {
		if !volumes[p.Name] || p.Type != storage.PartitionType(p.Name) {
			return fmt.Errorf("its partition %d (%s) is no volume of the node's system disk", p.Number, describe(p))
		}
	}
	return nil
}

// describeAll names the partitions found on a disk.
func describeAll(parts []gpt.Partition) string {
	if len(parts) == 0 {
		return "no partitions"
	}
	var all []string
	for _, p := range parts {
		all = append(all, fmt.Sprintf("partition %d (%s)", p.Number, describe(p)))
	}
	return strings.Join(all, ", ")
}

// fits refuses an image whose store or hash tree is larger than the definitions make slot A.
func (l layout) fits(h upgrade.Header) error {
	var verity, data *definedPartition
	for n, d := range l {
		switch _, isVerity, ok := arch.ByStoreType(d.typ); {
		case ok && isVerity && verity == nil:
			verity = &l[n]
		case ok && !isVerity && data == nil:
			data = &l[n]
		}
	}
	for _, part := range []struct {
		what string
		d    *definedPartition
		size int64
	}{{"store", data, h.Store.Size}, {"hash tree", verity, h.Verity.Size}} {
		if part.d.maxSize > 0 && part.size > part.d.maxSize {
			return fmt.Errorf("the image's %s of %d bytes does not fit slot A's partition of %d bytes, which %s defines", part.what, part.size, part.d.maxSize, part.d.file)
		}
	}
	return nil
}
