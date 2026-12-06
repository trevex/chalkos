package upgrade

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"

	"github.com/chalkos-dev/chalkos/pkg/esp"
	"github.com/chalkos-dev/chalkos/pkg/image/imagetest"
	"github.com/chalkos-dev/chalkos/pkg/imagepart"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
	"github.com/chalkos-dev/chalkos/pkg/secureboot"
	"github.com/chalkos-dev/chalkos/pkg/storage/gpt"
	"github.com/chalkos-dev/chalkos/pkg/storeslot"
	"github.com/chalkos-dev/chalkos/pkg/tool"
	"github.com/chalkos-dev/chalkos/pkg/uki/ukitest"
	"github.com/chalkos-dev/chalkos/pkg/upgrade/upgradetest"
)

// TestUpgradeAndFallBack installs an image as the next generation, boots it until its tries are
// used up, and finds the disk booting the image before; installed again, the image gets another
// generation, and once blessed, a boot of it is final.
func TestUpgradeAndFallBack(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 2)
	l := newLab(t, old)
	oldUKI := l.file("chalkos_1.efi")
	rescue := upgradetest.UKI(map[string]string{"IMAGE_ID": "rescue", "IMAGE_VERSION": "1"}, old.Root)
	os.WriteFile(filepath.Join(l.esp, esp.LinuxDir, "rescue_7.efi"), rescue, 0o644)
	// A UKI is of the image its os-release names, whatever its file is called.
	other := upgradetest.UKI(map[string]string{"IMAGE_ID": "rescue", "IMAGE_VERSION": "2"}, newImage(t, "r", 3).Root)
	os.WriteFile(filepath.Join(l.esp, esp.LinuxDir, "chalkos_rescue.efi"), other, 0o644)
	res, err := l.install(img)
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry != "chalkos_2+2.efi" || !res.Wrote {
		t.Errorf("result %+v", res)
	}
	parts := l.table()
	if parts[4].Name != "store-verity_"+storeslot.LabelID(img.Root) || parts[5].Name != "store_"+storeslot.LabelID(img.Root) ||
		parts[2].Name != "store-verity_"+storeslot.LabelID(old.Root) || parts[3].Name != "store_"+storeslot.LabelID(old.Root) {
		t.Errorf("labels %q %q %q %q", parts[2].Name, parts[3].Name, parts[4].Name, parts[5].Name)
	}
	if !bytes.Equal(l.file("chalkos_1.efi"), oldUKI) {
		t.Error("the running UKI changed")
	}
	l.boots(img, 2)
	if !bytes.Equal(l.file("rescue_7.efi"), rescue) || !bytes.Equal(l.file("chalkos_rescue.efi"), other) {
		t.Error("a UKI of another image changed")
	}

	// Two boots that are never found healthy use the tries up.
	for range 2 {
		if e := l.attempt(); !bytes.Equal(e.RootHash, img.Root) {
			t.Fatalf("booted %s", e.File)
		}
	}
	if e, name := l.boot(); name != "a" || e.File != "chalkos_1.efi" {
		t.Errorf("after the tries the disk boots %s from %s, want a", name, e.File)
	}
	if l.file("chalkos_2+0-2.efi") == nil {
		t.Error("the failed UKI is gone")
	}

	// Installed again, the image is the next generation, and the entry that failed is retired.
	if res, err = l.install(img); err != nil {
		t.Fatal(err)
	}
	if res.Entry != "chalkos_3+2.efi" || l.file("chalkos_2+0-2.efi") != nil {
		t.Errorf("installed again as %s, the failed UKI kept: %v", res.Entry, l.file("chalkos_2+0-2.efi") != nil)
	}
	l.boots(img, 2)
	l.bless(l.attempt())
	for range 3 {
		if e := l.attempt(); e.File != "chalkos_3.efi" {
			t.Errorf("a blessed boot booted %s", e.File)
		}
	}
}

// TestFourKnDisk upgrades a node whose disk has 4096-byte sectors, which sfdisk counts sizes in: a
// store larger than an eighth of the 1 MiB slot fits, and one larger than the slot is refused
// before anything changes.
func TestFourKnDisk(t *testing.T) {
	old := newImageOfBlocks(t, "a", 3, 100)
	l := newLabOf(t, old, 4096)
	img := newImageOfBlocks(t, "b", 2, 200)
	if _, err := l.install(img); err != nil {
		t.Fatal(err)
	}
	l.boots(img, 2)

	l = newLabOf(t, old, 4096)
	before := l.table()
	l.node.Change = func(what string) error {
		t.Errorf("changed: %s", what)
		return errCrash
	}
	if _, err := l.install(newImageOfBlocks(t, "b", 2, 300)); err == nil || !strings.Contains(err.Error(), "do not fit the slot's partitions of 1048576 and 262144 bytes") {
		t.Errorf("install = %v, want the store refused as too large", err)
	}
	for n, p := range l.table() {
		if before[n] != p {
			t.Errorf("partition %d changed", n)
		}
	}
}

// TestDowngrade goes back to the image the node ran before: it becomes the next generation, so it
// boots first, from the slot that still holds its store, and the disk falls back to the newer
// image once its tries are used up.
func TestDowngrade(t *testing.T) {
	older, newer := newImage(t, "a", 1), newImage(t, "b", 3)
	l := newLab(t, older)
	if _, err := l.install(newer); err != nil {
		t.Fatal(err)
	}
	l.bless(l.attempt())
	l.runFrom(newer, "chalkos_2.efi", 4, 5)
	l.writes = map[int]int{}
	res, err := l.install(older)
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry != "chalkos_3+1.efi" || res.Wrote || len(l.writes) != 0 {
		t.Errorf("result %+v, writes %v; want the older image's slot reused as generation 3", res, l.writes)
	}
	l.boots(older, 1)
	l.attempt()
	if e, name := l.boot(); name != "b" || e.File != "chalkos_2.efi" {
		t.Errorf("after the tries the disk boots %s from %s, want b", name, e.File)
	}
	if _, err := l.install(older); err != nil {
		t.Fatal(err)
	}
	l.bless(l.attempt())
	if e := l.attempt(); e.File != "chalkos_4.efi" {
		t.Errorf("after blessing the downgrade the disk boots %s", e.File)
	}
}

// TestGenerationsPastNine upgrades a node again and again: each upgrade's entry is the next
// generation, and chalkos_10.efi boots before chalkos_9.efi, as systemd-boot compares numbers in
// IDs as numbers.
func TestGenerationsPastNine(t *testing.T) {
	images := []image{newImage(t, "a", 3), newImage(t, "b", 3)}
	l := newLab(t, images[0])
	for generation := 2; generation <= 11; generation++ {
		img := images[(generation-1)%2]
		res, err := l.install(img)
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf("chalkos_%d+3.efi", generation); res.Entry != want {
			t.Fatalf("entry %s, want %s", res.Entry, want)
		}
		l.boots(img, 3)
		e := l.attempt()
		l.bless(e)
		// The images take turns in the slots: slot B, partitions 4 and 5, holds the even generations.
		verity := 2
		if generation%2 == 0 {
			verity = 4
		}
		l.runFrom(img, e.ID, verity, verity+1)
	}
	if e, name := l.boot(); name != "a" || e.File != "chalkos_11.efi" {
		t.Errorf("the disk boots %s from %s, want a from chalkos_11.efi", name, e.File)
	}
}

// TestGenerationsByName counts the generation a name on the ESP gives the image, whatever its UKI
// holds, as systemd-boot orders the entry by its name: an upgrade's entry is the next one. A UKI
// that cannot be read is retired, as the image's other entries; one of another image stays, as
// does one whose os-release names no image ID, which systemd-boot sorts by its ID.
func TestGenerationsByName(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	rescue := upgradetest.UKI(map[string]string{"IMAGE_ID": "rescue", "IMAGE_VERSION": "1"}, old.Root)
	nixos := upgradetest.UKI(map[string]string{"ID": "nixos", "VERSION_ID": "26.05"}, newImage(t, "c", 3).Root)
	for _, tc := range []struct {
		name, file string
		uki        []byte
		want       string
		kept       bool
	}{
		{"an unreadable UKI", "chalkos_9.efi", []byte("not a UKI"), "chalkos_10+3.efi", false},
		{"another image's", "chalkos_2.efi", rescue, "chalkos_3+3.efi", true},
		{"one without an image ID", "chalkos_5.efi", nixos, "chalkos_6+3.efi", true},
		{"a huge generation", "chalkos_18446744073709551614.efi", []byte("not a UKI"), "chalkos_18446744073709551615+3.efi", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, old)
			if err := os.WriteFile(filepath.Join(l.esp, esp.LinuxDir, tc.file), tc.uki, 0o644); err != nil {
				t.Fatal(err)
			}
			res, err := l.install(img)
			if err != nil || res.Entry != tc.want {
				t.Fatalf("install = %+v, %v; want %s", res, err, tc.want)
			}
			if kept := l.file(tc.file) != nil; kept != tc.kept {
				t.Errorf("%s kept: %v, want %v", tc.file, kept, tc.kept)
			}
			l.boots(img, 3)
		})
	}
}

// TestUpgradeFromSlotB runs the image of slot B and installs the next into slot A, never
// writing slot B or its UKI.
func TestUpgradeFromSlotB(t *testing.T) {
	a, b, c := newImage(t, "a", 3), newImage(t, "b", 3), newImage(t, "c", 3)
	l := newLab(t, a)
	if _, err := l.install(b); err != nil {
		t.Fatal(err)
	}
	e := l.attempt()
	l.bless(e)
	l.runFrom(b, "chalkos_2.efi", 4, 5)
	l.writes = map[int]int{}
	bUKI := l.file("chalkos_2.efi")
	res, err := l.install(c)
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry != "chalkos_3+3.efi" {
		t.Errorf("entry %s", res.Entry)
	}
	if l.writes[2] != 1 || l.writes[3] != 1 || l.writes[4]+l.writes[5] != 0 {
		t.Errorf("writes %v, want partitions 2 and 3 once", l.writes)
	}
	if l.file("chalkos_1.efi") != nil {
		t.Error("slot A's old UKI stayed")
	}
	if !bytes.Equal(l.file("chalkos_2.efi"), bUKI) {
		t.Error("the running UKI changed")
	}
	l.boots(c, 3)
}

// TestAlreadyStaged installs the image that boots next again: nothing changes while its entry has
// tries left and the slot holds its store. Once the slot was changed, or the tries were used up,
// it is installed anew, as the next generation.
func TestAlreadyStaged(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	l := newLab(t, old)
	if _, err := l.install(img); err != nil {
		t.Fatal(err)
	}
	unchanged := func(want string) {
		t.Helper()
		l.node.Change = func(what string) error {
			t.Errorf("changed: %s", what)
			return errCrash
		}
		defer func() { l.node.Change = nil }()
		res, err := l.install(img)
		if err != nil || !res.AlreadyStaged || res.Entry != want || res.Wrote {
			t.Errorf("installing the staged image: %+v, %v; want it staged as %s", res, err, want)
		}
	}
	unchanged("chalkos_2+3.efi")
	// A boot of it that was not found healthy, after which the node runs the old image again.
	l.attempt()
	unchanged("chalkos_2+2-1.efi")

	// Another program changed the slot's UUIDs, so the entry would find no store.
	l.setUUID(5, gpt.NewUUID())
	res, err := l.install(img)
	if err != nil || res.AlreadyStaged || res.Entry != "chalkos_3+3.efi" {
		t.Errorf("installing the image into a changed slot: %+v, %v", res, err)
	}
	l.boots(img, 3)

	// Its tries used up, the image is installed again.
	for range 3 {
		l.attempt()
	}
	if res, err = l.install(img); err != nil || res.AlreadyStaged || res.Entry != "chalkos_4+3.efi" {
		t.Errorf("installing the image whose tries were used up: %+v, %v", res, err)
	}
	l.boots(img, 3)
}

// TestStageAndActivate stages an image without activating it: the disk boots the running image,
// and the UKI waits under its staged name with the generation it was staged with, which an install
// of the image again keeps. Activate refuses another image and, stopped before its rename, leaves
// the UKI staged; then it makes the image boot next with its tries and, asked again, answers that
// it boots next already. Once the node runs it, staging another image replaces the image before,
// so a rollback is refused, and staging a third replaces the staged one.
func TestStageAndActivate(t *testing.T) {
	a, b, c, d := newImage(t, "a", 3), newImage(t, "b", 2), newImage(t, "c", 3), newImage(t, "d", 3)
	l := newLab(t, a)
	ctx := context.Background()
	var refusal *RefusalError
	if _, err := l.node.Activate(ctx, b.Root); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "no image is staged in the inactive slot") {
		t.Errorf("activate without a staged image = %v, want a refusal", err)
	}
	if res := l.stage(b); res.Active || res.AlreadyStaged || res.Entry != ".staged-chalkos_2.efi" || !res.Wrote {
		t.Errorf("stage = %+v", res)
	}
	if e, name := l.boot(); name != "a" || e.File != "chalkos_1.efi" {
		t.Errorf("the disk boots %s from %s, want a", name, e.File)
	}
	if staged, ok, err := esp.Staged(l.esp, "chalkos"); !ok || err != nil || !bytes.Equal(staged.RootHash, b.Root) || staged.Generation != 2 {
		t.Errorf("staged = %+v, %v, %v", staged, ok, err)
	}
	if res := l.stage(b); res.Active || !res.AlreadyStaged || res.Entry != ".staged-chalkos_2.efi" || res.Wrote {
		t.Errorf("staging the staged image again = %+v", res)
	}
	// CheckStaged is asked only once the image staged is the one asked for, and its error refuses.
	var checked [][]byte
	l.node.CheckStaged = func(rootHash []byte) error {
		checked = append(checked, rootHash)
		return errors.New("no config")
	}
	if _, err := l.node.Activate(ctx, c.Root); !errors.As(err, &refusal) || !strings.Contains(err.Error(), fmt.Sprintf("the image staged in the inactive slot is %x, not %x", b.Root, c.Root)) {
		t.Errorf("activate another image = %v, want a refusal", err)
	}
	if _, err := l.node.Activate(ctx, b.Root); !errors.As(err, &refusal) || err.Error() != "no config" || l.file(".staged-chalkos_2.efi") == nil {
		t.Errorf("an activation CheckStaged refuses = %v, want a refusal; the staged UKI kept: %v", err, l.file(".staged-chalkos_2.efi") != nil)
	}
	if len(checked) != 1 || !bytes.Equal(checked[0], b.Root) {
		t.Errorf("CheckStaged checked %x, want %x alone", checked, b.Root)
	}
	l.node.CheckStaged = func([]byte) error { return nil }
	l.node.Change = func(what string) error { return errCrash }
	if _, err := l.node.Activate(ctx, b.Root); !errors.Is(err, errCrash) || errors.As(err, &refusal) || l.file(".staged-chalkos_2.efi") == nil {
		t.Errorf("an activation stopped before its rename = %v, want no refusal; the staged UKI kept: %v", err, l.file(".staged-chalkos_2.efi") != nil)
	}
	l.node.Change = nil
	res, err := l.node.Activate(ctx, b.Root)
	if err != nil || !res.Active || res.AlreadyStaged || res.Entry != "chalkos_2+2.efi" {
		t.Fatalf("activate = %+v, %v", res, err)
	}
	l.boots(b, 2)
	if res, err := l.node.Activate(ctx, b.Root); err != nil || !res.Active || !res.AlreadyStaged || res.Entry != "chalkos_2+2.efi" {
		t.Errorf("activate again = %+v, %v", res, err)
	}

	l.bless(l.attempt())
	l.runFrom(b, "chalkos_2.efi", 4, 5)
	if res, err := l.node.Activate(ctx, b.Root); err != nil || !res.AlreadyInstalled {
		t.Errorf("activate the running image = %+v, %v", res, err)
	}
	if res := l.stage(c); res.Entry != ".staged-chalkos_3.efi" || l.file("chalkos_1.efi") != nil {
		t.Errorf("stage = %+v; the image before kept: %v", res, l.file("chalkos_1.efi") != nil)
	}
	if _, err := l.node.Rollback(ctx, a.Root, nil, nil); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("the image %x is staged in the inactive slot", c.Root)) {
		t.Errorf("rollback while an image is staged = %v", err)
	}
	// The staged UKI's generation counts as an entry's: the image staged next takes the one above.
	if res := l.stage(d); res.Entry != ".staged-chalkos_4.efi" || !res.Wrote || l.file(".staged-chalkos_3.efi") != nil {
		t.Errorf("stage another image = %+v; the staged UKI before kept: %v", res, l.file(".staged-chalkos_3.efi") != nil)
	}
	if staged, ok, err := esp.Staged(l.esp, "chalkos"); !ok || err != nil || !bytes.Equal(staged.RootHash, d.Root) {
		t.Errorf("staged = %+v, %v, %v", staged, ok, err)
	}
	if res, err := l.node.Activate(ctx, d.Root); err != nil || res.Entry != "chalkos_4+3.efi" {
		t.Errorf("activate = %+v, %v", res, err)
	}
	l.boots(d, 3)
}

// TestDeactivate undoes an activation: the UKI goes back under its staged name, the disk boots the
// running image again, and a second activation names the entry as the first did. It refuses
// without an image staged and for another image, answers that a staged image is inactive already,
// and leaves the entry booting next when stopped before its rename.
func TestDeactivate(t *testing.T) {
	a, b, c := newImage(t, "a", 3), newImage(t, "b", 2), newImage(t, "c", 3)
	l := newLab(t, a)
	ctx := context.Background()
	var refusal *RefusalError
	if _, err := l.node.Deactivate(ctx, b.Root); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "no image is staged in the inactive slot") {
		t.Errorf("deactivate without a staged image = %v, want a refusal", err)
	}
	l.stage(b)
	if inactive, err := l.node.Deactivate(ctx, b.Root); err != nil || !inactive {
		t.Errorf("deactivate a staged image = %v, %v, want inactive already", inactive, err)
	}
	if res, err := l.node.Activate(ctx, b.Root); err != nil || res.Entry != "chalkos_2+2.efi" {
		t.Fatalf("activate = %+v, %v", res, err)
	}
	if _, err := l.node.Deactivate(ctx, c.Root); !errors.As(err, &refusal) || !strings.Contains(err.Error(), fmt.Sprintf("the image %x boots next from chalkos_2+2.efi, not %x", b.Root, c.Root)) {
		t.Errorf("deactivate another image = %v, want a refusal", err)
	}
	l.node.Change = func(string) error { return errCrash }
	if _, err := l.node.Deactivate(ctx, b.Root); !errors.Is(err, errCrash) || l.file("chalkos_2+2.efi") == nil {
		t.Errorf("a deactivation stopped before its rename = %v; the entry kept: %v", err, l.file("chalkos_2+2.efi") != nil)
	}
	l.node.Change = nil
	if inactive, err := l.node.Deactivate(ctx, b.Root); err != nil || inactive {
		t.Fatalf("deactivate = %v, %v", inactive, err)
	}
	if l.file(".staged-chalkos_2.efi") == nil || l.file("chalkos_2+2.efi") != nil {
		t.Errorf("the UKI is not back under its staged name")
	}
	if e, name := l.boot(); name != "a" || e.File != "chalkos_1.efi" {
		t.Errorf("the disk boots %s from %s, want a", name, e.File)
	}
	if res, err := l.node.Activate(ctx, b.Root); err != nil || res.Entry != "chalkos_2+2.efi" {
		t.Errorf("activate again = %+v, %v", res, err)
	}
	if _, err := l.node.Deactivate(ctx, a.Root); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "the node runs the image") {
		t.Errorf("deactivate the running image = %v, want a refusal", err)
	}
}

// TestStagedGenerationsNeverGoBack stages an image after one that failed and fell back, whose
// entry the retirement removes, and stages another over it: the staged UKI's generation was
// chosen above the failed entry's, so the image staged next takes one above that, and no entry
// takes the ID of one the node booted before.
func TestStagedGenerationsNeverGoBack(t *testing.T) {
	a, b, c, d := newImage(t, "a", 3), newImage(t, "b", 2), newImage(t, "c", 3), newImage(t, "d", 3)
	l := newLab(t, a)
	ctx := context.Background()
	if res := l.stage(b); res.Entry != ".staged-chalkos_2.efi" {
		t.Fatalf("stage = %+v", res)
	}
	if res, err := l.node.Activate(ctx, b.Root); err != nil || res.Entry != "chalkos_2+2.efi" {
		t.Fatalf("activate = %+v, %v", res, err)
	}
	for range 2 {
		if e := l.attempt(); !bytes.Equal(e.RootHash, b.Root) {
			t.Fatalf("booted %s", e.File)
		}
	}
	if e, name := l.boot(); name != "a" || e.File != "chalkos_1.efi" || l.file("chalkos_2+0-2.efi") == nil {
		t.Fatalf("after the tries the disk boots %s from %s, want a beside the failed chalkos_2+0-2.efi", name, e.File)
	}
	if res := l.stage(c); res.Entry != ".staged-chalkos_3.efi" || l.file("chalkos_2+0-2.efi") != nil {
		t.Fatalf("stage = %+v; the failed UKI kept: %v", res, l.file("chalkos_2+0-2.efi") != nil)
	}
	if res := l.stage(d); res.Entry != ".staged-chalkos_4.efi" {
		t.Errorf("stage over the staged image = %+v, want generation 4", res)
	}
	if res, err := l.node.Activate(ctx, d.Root); err != nil || res.Entry != "chalkos_4+3.efi" {
		t.Errorf("activate = %+v, %v", res, err)
	}
	l.boots(d, 3)
}

// TestUpgradeWhoseActivationFails stops an upgrade at its activation: the error is a StagedError
// that names the staged UKI, and the image stays staged for a later activation.
func TestUpgradeWhoseActivationFails(t *testing.T) {
	a, b := newImage(t, "a", 3), newImage(t, "b", 2)
	l := newLab(t, a)
	l.node.Change = func(what string) error {
		if what == "name the UKI chalkos_2+2.efi" {
			return errCrash
		}
		return nil
	}
	_, err := l.install(b)
	var staged *StagedError
	if !errors.As(err, &staged) || !errors.Is(err, errCrash) || staged.Result.Entry != ".staged-chalkos_2.efi" || !staged.Result.Wrote ||
		err.Error() != "the image is staged as .staged-chalkos_2.efi, but its activation failed: crash" {
		t.Fatalf("upgrade = %v, want the image staged", err)
	}
	l.node.Change = nil
	if res, err := l.node.Activate(context.Background(), b.Root); err != nil || res.Entry != "chalkos_2+2.efi" {
		t.Errorf("activate = %+v, %v", res, err)
	}
	l.boots(b, 2)
}

var errCrash = errors.New("crash")

// TestInterruptedUpgrade stops an upgrade before each change it makes: the disk boots the running
// image or the new one with all its tries, and the upgrade run again completes, without writing
// the slot again once it held the image.
func TestInterruptedUpgrade(t *testing.T) {
	a, b, c := newImage(t, "a", 3), newImage(t, "b", 3), newImage(t, "c", 3)
	for _, start := range []struct {
		name string
		lab  func(t *testing.T) *lab
		img  image
	}{
		{"from slot A with slot B empty", func(t *testing.T) *lab { return newLab(t, a) }, b},
		// The retirement removes slot A's UKI and labels.
		{"from slot B with slot A holding an image", func(t *testing.T) *lab {
			l := newLab(t, a)
			if _, err := l.install(b); err != nil {
				t.Fatal(err)
			}
			l.bless(l.attempt())
			l.runFrom(b, "chalkos_2.efi", 4, 5)
			return l
		}, c},
		// The retirement removes the UKI of an image the node fell back from and a UKI left half
		// written.
		{"with a failed image and a temporary file", func(t *testing.T) *lab {
			l := newLab(t, a)
			if _, err := l.install(b); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				l.attempt()
			}
			staged, err := esp.Temporary(l.esp, b.Root)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(staged, b.UKI[:100], 0o644); err != nil {
				t.Fatal(err)
			}
			return l
		}, c},
	} {
		t.Run(start.name, func(t *testing.T) {
			var changes []string
			l := start.lab(t)
			l.node.Change = func(what string) error {
				changes = append(changes, what)
				return nil
			}
			full, err := l.install(start.img)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("changes: %q", changes)
			// A slot that held the image before is never written; one that did not is written until
			// the hash tree was.
			written := !full.Wrote
			for i, change := range changes {
				written = written || i > 0 && changes[i-1] == "write the hash tree"
				t.Run(change, func(t *testing.T) {
					l := start.lab(t)
					calls := 0
					l.node.Change = func(string) error {
						calls++
						if calls == i+1 {
							return errCrash
						}
						return nil
					}
					if _, err := l.install(start.img); !errors.Is(err, errCrash) {
						t.Fatalf("install = %v, want the crash", err)
					}
					l.bootsRunningOr(start.img, 3)
					l.node.Change = nil
					res, err := l.install(start.img)
					if err != nil {
						t.Fatal(err)
					}
					if res.Wrote == written {
						t.Errorf("wrote the slot: %v, after the crash at %q", res.Wrote, change)
					}
					l.boots(start.img, 3)
				})
			}
		})
	}
}

// TestInterruptedTransfer cuts the stream at points within the store, the hash tree and the UKI.
func TestInterruptedTransfer(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	store, hash, uki := int64(len(img.Store)), int64(len(img.HashTree)), int64(len(img.UKI))
	for _, cut := range []int64{0, store / 2, store, store + hash/2, store + hash, store + hash + uki/2, store + hash + uki - 1} {
		l := newLab(t, old)
		if _, err := l.node.Install(context.Background(), img.header, io.LimitReader(img.Stream(), cut)); err == nil || !strings.Contains(err.Error(), "receive") {
			t.Errorf("a stream cut after %d bytes: %v", cut, err)
		}
		l.bootsRunningOr(img, 3)
		if _, err := l.install(img); err != nil {
			t.Fatal(err)
		}
		l.boots(img, 3)
	}
}

// TestRefusesBeforeChanging checks what is refused before anything changes.
func TestRefusesBeforeChanging(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	// What the node itself fails at; Install refuses the rest with a RefusalError.
	nodeFailures := map[string]bool{
		"an entry that boots another store":                      true,
		"no second slot":                                         true,
		"the inactive slot carrying a UUID of the running store": true,
		"a generation past a uint64's range":                     true,
		"no generation after the highest":                        true,
	}
	for _, tc := range []struct {
		name   string
		header func(h *Header)
		setup  func(l *lab)
		want   string
	}{
		{"another image ID", func(h *Header) { h.ImageID = "other" }, nil, "image ID is other"},
		{"another platform", func(h *Header) { h.Platform = "kvm" }, nil, "platform is kvm, the node's metal"},
		{"no platform", func(h *Header) { h.Platform = "" }, nil, "platform are required"},
		{"another architecture", func(h *Header) { h.Architecture = "arm64" }, nil, "the image is built for arm64, this machine for x86-64"},
		{"a store larger than the slot", func(h *Header) { h.Store.Size = 2 << 20 }, nil, "do not fit"},
		// An upgrade leaves the boot loader as it is.
		{"a boot loader", func(h *Header) { h.BootLoader = imagepart.Part{Size: 1, SHA256: upgradetest.Sum([]byte{1})} }, nil, "boot loader"},
		// The node booted generation 2, which is counted, and falls back to generation 1.
		{"a running boot not found healthy", nil, func(l *lab) {
			os.Rename(filepath.Join(l.esp, esp.LinuxDir, "chalkos_1.efi"), filepath.Join(l.esp, esp.LinuxDir, "chalkos_2+2-1.efi"))
			os.WriteFile(filepath.Join(l.esp, esp.LinuxDir, "chalkos_1.efi"), newImage(t, "z", 3).UKI, 0o644)
			l.setVariable("LoaderEntrySelected", "chalkos_2.efi")
		}, "not been found healthy"},
		{"an entry that boots another store", nil, func(l *lab) { l.setVariable("LoaderEntrySelected", "chalkos_9.efi") }, "not on the ESP"},
		{"no second slot", nil, func(l *lab) {
			if out, err := l.sfdisk("--delete", l.disk, "5").CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		}, "needs two slots"},
		{"the inactive slot carrying a UUID of the running store", nil, func(l *lab) {
			data, _ := storeslot.PartitionUUIDs(old.Root)
			l.setUUID(5, data)
		}, "the inactive slot carries"},
		// Names chalkd never writes, placed by hand or corrupted.
		{"a booted entry with a leading zero", nil, func(l *lab) {
			os.Rename(filepath.Join(l.esp, esp.LinuxDir, "chalkos_1.efi"), filepath.Join(l.esp, esp.LinuxDir, "chalkos_01.efi"))
			l.setVariable("LoaderEntrySelected", "chalkos_01.efi")
		}, "chalkos_01.efi on the ESP is not named chalkos_<generation>.efi"},
		// A copy of the running UKI the upgrade keeps, which systemd-boot may sort above the new
		// entry.
		{"a kept copy with a leading zero", nil, func(l *lab) {
			os.WriteFile(filepath.Join(l.esp, esp.LinuxDir, "chalkos_01.efi"), old.UKI, 0o644)
		}, "chalkos_01.efi on the ESP is not named chalkos_<generation>.efi"},
		{"a kept copy with a counter past an int32", nil, func(l *lab) {
			os.WriteFile(filepath.Join(l.esp, esp.LinuxDir, "chalkos_7+2147483648.efi"), old.UKI, 0o644)
		}, "chalkos_7+2147483648.efi on the ESP is not named chalkos_<generation>.efi"},
		{"a kept copy named by no generation", nil, func(l *lab) {
			os.WriteFile(filepath.Join(l.esp, esp.LinuxDir, "chalkos_5.1.efi"), old.UKI, 0o644)
		}, "chalkos_5.1.efi on the ESP is not named chalkos_<generation>.efi"},
		{"a generation past a uint64's range", nil, func(l *lab) {
			os.WriteFile(filepath.Join(l.esp, esp.LinuxDir, "chalkos_18446744073709551616.efi"), []byte("not a UKI"), 0o644)
		}, "too large"},
		{"no generation after the highest", nil, func(l *lab) {
			os.WriteFile(filepath.Join(l.esp, esp.LinuxDir, "chalkos_18446744073709551615.efi"), []byte("not a UKI"), 0o644)
		}, "too large"},
		// A node's ESP keeps the size its install laid out, which a larger UKI outgrows.
		{"an ESP without room for the UKI", nil, func(l *lab) {
			l.node.ESPSpace = func(string) (esp.Space, error) { return esp.Space{Free: 0, Block: 512}, nil }
		}, "the ESP has 0 bytes free, and the UKI of "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, old)
			if tc.setup != nil {
				tc.setup(l)
			}
			before := l.table()
			files, _ := os.ReadDir(filepath.Join(l.esp, esp.LinuxDir))
			l.node.Change = func(what string) error {
				t.Errorf("changed: %s", what)
				return errCrash
			}
			h := img.header
			if tc.header != nil {
				tc.header(&h)
			}
			_, err := l.node.Install(context.Background(), h, img.Stream())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("install = %v, want %q", err, tc.want)
			}
			if _, refusal := errors.AsType[*RefusalError](err); refusal == nodeFailures[tc.name] {
				t.Errorf("install = %v, a RefusalError: %v, want %v", err, refusal, !refusal)
			}
			for n, p := range l.table() {
				if before[n] != p {
					t.Errorf("partition %d changed", n)
				}
			}
			if after, _ := os.ReadDir(filepath.Join(l.esp, esp.LinuxDir)); len(after) != len(files) {
				t.Errorf("the ESP holds %d files, %d before", len(after), len(files))
			}
		})
	}

	l := newLab(t, old)
	l.node.Change = func(what string) error {
		t.Errorf("changed: %s", what)
		return errCrash
	}
	if res, err := l.install(old); err != nil || !res.AlreadyInstalled {
		t.Errorf("installing the running image: %+v, %v", res, err)
	}
}

// TestRefusesBeforeActivating checks what is refused once the image arrived: the slot stays
// retired and the disk boots the running image.
func TestRefusesBeforeActivating(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	flip := func(b []byte, i int) []byte {
		c := bytes.Clone(b)
		c[i] ^= 1
		return c
	}
	withOSRelease := func(edit func(map[string]string)) image {
		c := img
		osRelease := upgradetest.OSRelease("chalkos", 3)
		edit(osRelease)
		c.UKI = upgradetest.UKI(osRelease, img.Root)
		return withHeader(c)
	}
	otherStore := img
	otherStore.UKI = upgradetest.UKI(upgradetest.OSRelease("chalkos", 3), old.Root)
	noTries := img
	noTries.UKI = upgradetest.UKI(upgradetest.OSRelease("chalkos", 0), img.Root)
	otherArch := img
	otherArch.UKI = ukitest.WithMachine(img.UKI, 0xaa64)
	// Another store than the running one: an upgrade carrying that is refused before it starts.
	wrongRoot := img
	wrongRoot.Root = newImage(t, "c", 3).Root
	for _, tc := range []struct {
		name string
		img  image
		want string
	}{
		{"a corrupted store", func() image { c := img; c.Store = flip(img.Store, 100); return c }(), "store's SHA-256"},
		{"a corrupted hash tree", func() image { c := img; c.HashTree = flip(img.HashTree, 600); return c }(), "hash tree's SHA-256"},
		{"a store that does not match the root hash", withHeader(wrongRoot), "root hash"},
		{"a corrupted UKI", func() image { c := img; c.UKI = flip(img.UKI, 700); return c }(), "UKI's SHA-256"},
		{"a UKI of another platform", withOSRelease(func(o map[string]string) { o["CHALKOS_PLATFORM"] = "kvm" }), "platform is \"kvm\""},
		// systemd-boot would order the entry by the version before its generation.
		{"a UKI with an image version", withOSRelease(func(o map[string]string) { o["IMAGE_VERSION"] = "0.3.0" }), "sets IMAGE_VERSION to \"0.3.0\""},
		{"a UKI without IMAGE_VERSION", withOSRelease(func(o map[string]string) { delete(o, "IMAGE_VERSION") }), "has no IMAGE_VERSION"},
		{"a UKI booting another store", withHeader(otherStore), "boots another store"},
		{"a UKI without boot tries", withHeader(noTries), "boot tries"},
		{"a UKI of another architecture", withHeader(otherArch), "the UKI is built for arm64, but the image names x86-64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, old)
			_, err := l.node.Install(context.Background(), tc.img.header, io.MultiReader(bytes.NewReader(tc.img.Store), bytes.NewReader(tc.img.HashTree), bytes.NewReader(tc.img.UKI)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("install = %v, want %q", err, tc.want)
			}
			if e, name := l.boot(); name != "a" {
				t.Errorf("the disk boots %s from %s", name, e.File)
			}
			if p := l.table(); p[4].Name != storeslot.EmptyLabel || p[5].Name != storeslot.EmptyLabel {
				t.Errorf("the slot is labelled %q and %q", p[4].Name, p[5].Name)
			}
			if temp := l.tempUKIs(); len(temp) != 0 {
				t.Errorf("the ESP keeps %q", temp)
			}
		})
	}
}

// withHeader gives an image the header of its store and UKI as they are.
func withHeader(img image) image {
	img.header = img.headerFor(img.UKI)
	img.header.RootHash = img.Root
	return img
}

// TestSecureBoot checks the UKI against the firmware's db when Secure Boot is on.
func TestSecureBoot(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	dir := t.TempDir()
	key, cert, certDER := imagetest.Signer(t, dir, "db")
	_, _, otherDER := imagetest.Signer(t, dir, "other")
	signed := img
	signed.UKI = imagetest.Sign(t, img.UKI, key, cert)
	signed.header = signed.headerFor(signed.UKI)

	for _, tc := range []struct {
		name       string
		secureBoot byte
		db         []byte
		img        image
		want       string
	}{
		{"unsigned", 1, certDER, img, "Secure Boot would refuse the UKI: the image is not signed"},
		{"signed by another key", 1, otherDER, signed, "not in db"},
		{"signed", 1, certDER, signed, ""},
		{"Secure Boot off", 0, otherDER, img, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, old)
			l.setGlobal("SecureBoot", secureboot.GlobalVendor, []byte{tc.secureBoot})
			l.setGlobal("SetupMode", secureboot.GlobalVendor, []byte{0})
			l.setGlobal("db", secureboot.SecurityVendor, ukitest.SignatureList(tc.db))
			l.setGlobal("dbx", secureboot.SecurityVendor, nil)
			_, err := l.install(tc.img)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				l.boots(img, 3)
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("install = %v, want %q", err, tc.want)
			}
			if _, name := l.boot(); name != "a" {
				t.Errorf("the disk boots %s", name)
			}
		})
	}
}

// TestRebootHelps decides whether a reboot after an unhealthy boot leads the boot loader on.
func TestRebootHelps(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 2)
	for _, tc := range []struct {
		name   string
		booted string
		others map[string]image
		want   bool
	}{
		{"a blessed boot", "chalkos_2.efi", map[string]image{"chalkos_1.efi": old}, false},
		{"a try with tries left", "chalkos_2+1-1.efi", map[string]image{"chalkos_1.efi": old}, true},
		{"the last try", "chalkos_2+0-2.efi", map[string]image{"chalkos_1.efi": old}, true},
		{"the last try with a bad image besides", "chalkos_2+0-2.efi", map[string]image{"chalkos_1+0-3.efi": old}, false},
		{"the last try alone", "chalkos_2+0-2.efi", nil, false},
		{"a boot past its tries", "chalkos_2+0-5.efi", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, old)
			os.Remove(filepath.Join(l.esp, esp.LinuxDir, "chalkos_1.efi"))
			os.WriteFile(filepath.Join(l.esp, esp.LinuxDir, tc.booted), img.UKI, 0o644)
			for name, other := range tc.others {
				os.WriteFile(filepath.Join(l.esp, esp.LinuxDir, name), other.UKI, 0o644)
			}
			l.setVariable("LoaderEntrySelected", "chalkos_2.efi")
			entries, err := esp.Entries(l.esp)
			if err != nil {
				t.Fatal(err)
			}
			got, why := RebootHelps(entries, l.efivars, img.Root)
			if got != tc.want {
				t.Errorf("RebootHelps = %v (%s), want %v", got, why, tc.want)
			}
		})
	}
}

// tableLock is a lock that knows whether it is held.
type tableLock struct {
	mu   sync.Mutex
	held atomic.Bool
}

func (l *tableLock) Lock()   { l.mu.Lock(); l.held.Store(true) }
func (l *tableLock) Unlock() { l.held.Store(false); l.mu.Unlock() }

// watchedRunner runs commands as the runner it wraps, after showing each to check.
type watchedRunner struct {
	tool.Runner
	check func(ctx context.Context, name string, args []string)
}

func (r watchedRunner) Exec(ctx context.Context, c tool.Cmd) ([]byte, error) {
	r.check(ctx, c.Name, c.Args)
	return r.Runner.Exec(ctx, c)
}

// TestPartitionTableLocks checks that every read and change of the partition table runs while
// the node holds the lock it shares with chalkd's storage changes, and takes the disk's lock
// against other tools.
func TestPartitionTableLocks(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	l := newLab(t, old)
	lock := &tableLock{}
	l.node.TableLock = lock
	calls := 0
	l.node.Run = watchedRunner{Runner: l.node.Run, check: func(_ context.Context, name string, args []string) {
		if name != "sfdisk" {
			return
		}
		calls++
		if !lock.held.Load() {
			t.Errorf("sfdisk %v ran without the partition table's lock", args)
		}
		if !slices.Contains(args, "--lock=nonblock") {
			t.Errorf("sfdisk %v ran without locking the disk, or waits for its lock unbounded", args)
		}
	}}
	if _, err := l.install(img); err != nil {
		t.Fatal(err)
	}
	if calls == 0 {
		t.Error("no sfdisk call")
	}
	if lock.held.Load() {
		t.Error("the upgrade kept the partition table's lock")
	}
}

// TestChangesOutliveTheCaller cancels the upgrade's context as it changes the partition table: a
// client that goes away must not kill sfdisk while it writes.
func TestChangesOutliveTheCaller(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	l := newLab(t, old)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.node.Change = func(what string) error {
		if strings.HasPrefix(what, "set the UUID") || strings.HasPrefix(what, "label") {
			cancel()
		}
		return nil
	}
	l.node.Run = watchedRunner{Runner: l.node.Run, check: func(ctx context.Context, name string, args []string) {
		if name == "sfdisk" && slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--part-") }) && ctx.Err() != nil {
			t.Errorf("sfdisk %v ran with a cancelled context", args)
		}
	}}
	l.node.Install(ctx, img.header, img.Stream())
}

// holdDisk takes the disk's BSD lock, as another program changing its partitions would, until
// the returned release.
func (l *lab) holdDisk() func() {
	l.t.Helper()
	f, err := os.Open(l.disk)
	if err != nil {
		l.t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		l.t.Fatal(err)
	}
	var once sync.Once
	release := func() { once.Do(func() { f.Close() }) }
	l.t.Cleanup(release)
	return release
}

// TestDiskLockedElsewhere waits a bounded time for the disk's lock that another program holds,
// and fails the upgrade with why, instead of holding the partition table's lock, which chalkd's
// other requests wait for, as long as the other program holds the disk's.
func TestDiskLockedElsewhere(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	l := newLab(t, old)
	lock := &tableLock{}
	l.node.TableLock = lock
	l.node.LockWait = 500 * time.Millisecond
	// A program holds the disk's lock for good.
	release := l.holdDisk()
	start := time.Now()
	result := make(chan error, 1)
	go func() {
		_, err := l.install(img)
		result <- err
	}()
	var err error
	select {
	case err = <-result:
	case <-time.After(time.Minute):
		// Released, the disk lets the upgrade end before the test does.
		release()
		<-result
		t.Fatal("the upgrade waits for the disk's lock for good")
	}
	if err == nil || !strings.Contains(err.Error(), "locked") {
		t.Errorf("install = %v, want the disk locked", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("the upgrade waited %v for the disk's lock", d)
	}
	if lock.held.Load() {
		t.Error("the upgrade kept the partition table's lock")
	}
	if e, name := l.boot(); name != "a" {
		t.Errorf("the disk boots %s from %s", name, e.File)
	}
}

// stage installs img, failing the test on an error.
func (l *lab) stage(img image) Result {
	l.t.Helper()
	res, err := l.node.Install(context.Background(), img.header, img.Stream())
	if err != nil {
		l.t.Fatal(err)
	}
	return res
}

// tempUKIs are the UKIs on the ESP written under the temporary name.
func (l *lab) tempUKIs() []string {
	l.t.Helper()
	unnamed, err := esp.Unnamed(l.esp, "")
	if err != nil {
		l.t.Fatal(err)
	}
	staged, err := esp.StagedFiles(l.esp)
	if err != nil {
		l.t.Fatal(err)
	}
	return slices.DeleteFunc(unnamed, func(name string) bool { return slices.Contains(staged, name) })
}

// TestRemovesTheTemporaryUKI removes the UKI written under its temporary name when the upgrade
// fails after it was written, so it does not fill the ESP.
func TestRemovesTheTemporaryUKI(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	var changes []string
	l := newLab(t, old)
	l.node.Change = func(what string) error {
		changes = append(changes, what)
		return nil
	}
	if _, err := l.install(img); err != nil {
		t.Fatal(err)
	}
	written := slices.Index(changes, "write the UKI")
	if written < 0 {
		t.Fatalf("no change writes the UKI: %q", changes)
	}
	for _, failing := range changes[written+1:] {
		t.Run(failing, func(t *testing.T) {
			l := newLab(t, old)
			l.node.Change = func(what string) error {
				if what == failing {
					return errCrash
				}
				return nil
			}
			if _, err := l.install(img); !errors.Is(err, errCrash) {
				t.Fatalf("install = %v, want the failure", err)
			}
			if temp := l.tempUKIs(); len(temp) != 0 {
				t.Errorf("the ESP keeps %q", temp)
			}
		})
	}
}

// TestESPSpaceCountsTheRetiredUKIs installs an image whose UKI fits the ESP only once the
// retirement removed the UKI of the image staged before it, and refuses one that does not fit.
func TestESPSpaceCountsTheRetiredUKIs(t *testing.T) {
	old, first, next := newImage(t, "a", 3), newImage(t, "b", 3), newImage(t, "c", 3)
	l := newLab(t, old)
	l.stage(first)
	staged, err := esp.StagedFiles(l.esp)
	if err != nil || len(staged) != 1 {
		t.Fatalf("staged UKIs %q, %v", staged, err)
	}
	block := int64(512)
	blocks := func(n int64) int64 { return (n + block - 1) / block * block }
	fi, err := os.Stat(filepath.Join(l.esp, esp.LinuxDir, staged[0]))
	if err != nil {
		t.Fatal(err)
	}
	free := blocks(next.header.UKI.Size) - blocks(fi.Size())
	for _, tc := range []struct {
		free int64
		fits bool
	}{{free - 1, false}, {free, true}} {
		l.node.ESPSpace = func(string) (esp.Space, error) { return esp.Space{Free: tc.free, Block: block}, nil }
		_, err := l.node.Install(context.Background(), next.header, next.Stream())
		if fits := err == nil; fits != tc.fits {
			t.Errorf("with %d bytes free: install = %v", tc.free, err)
		}
		if !tc.fits && !errors.As(err, new(*RefusalError)) {
			t.Errorf("with %d bytes free: %v is no refusal", tc.free, err)
		}
	}
}

// TestHeaderValidate checks the header's boot loader, optional, with its size and SHA-256
// together, and bounded, and requires an architecture chalkos builds images for.
func TestHeaderValidate(t *testing.T) {
	img := newImage(t, "b", 3)
	for _, tc := range []struct {
		name, arch string
		size       int64
		sha256     []byte
		want       string
	}{
		{"none", "x86-64", 0, nil, ""},
		{"one", "x86-64", 100, upgradetest.Sum([]byte{1}), ""},
		{"no SHA-256", "x86-64", 100, nil, "together"},
		{"a SHA-256 alone", "x86-64", 0, upgradetest.Sum([]byte{1}), "together"},
		{"too large", "x86-64", 64 << 20, upgradetest.Sum([]byte{1}), "larger"},
		{"arm64", "arm64", 0, nil, ""},
		{"no architecture", "", 0, nil, "architecture"},
		{"a GOARCH", "amd64", 0, nil, "architecture"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := img.header
			h.Architecture, h.BootLoader = tc.arch, imagepart.Part{Size: tc.size, SHA256: tc.sha256}
			err := h.Validate()
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("Validate = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestSkippedStoreIsChecked installs an image again into the slot that holds it, though no entry
// boots it any more: the store and hash tree are not written again, but their SHA-256 is checked
// all the same.
func TestSkippedStoreIsChecked(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	for _, tc := range []struct {
		name string
		edit func(h *Header)
	}{
		{"store", func(h *Header) { h.Store.SHA256 = upgradetest.Sum(nil) }},
		{"hash tree", func(h *Header) { h.Verity.SHA256 = upgradetest.Sum(nil) }},
	} {
		l := newLab(t, old)
		if _, err := l.install(img); err != nil {
			t.Fatal(err)
		}
		os.Remove(filepath.Join(l.esp, esp.LinuxDir, "chalkos_2+3.efi"))
		h := img.header
		tc.edit(&h)
		clear(l.writes)
		if _, err := l.node.Install(context.Background(), h, img.Stream()); err == nil || !strings.Contains(err.Error(), "the "+tc.name+"'s SHA-256") {
			t.Errorf("install = %v, want the %s's SHA-256 refused", err, tc.name)
		}
		if len(l.writes) != 0 {
			t.Errorf("wrote partitions %v", l.writes)
		}
	}
}

// TestInstallsAnotherImageName installs an image of another name than the running one: a node
// may change its image's name through an upgrade, and the check of its config against the image's
// schemas is what guards that.
func TestInstallsAnotherImageName(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	osRelease := upgradetest.OSRelease("chalkos", 3)
	osRelease["CHALKOS_IMAGE"] = "gpu-metal"
	img.UKI = upgradetest.UKI(osRelease, img.Root)
	l := newLab(t, old)
	res, err := l.install(withHeader(img))
	if err != nil || res.AlreadyInstalled || res.Entry == "" {
		t.Fatalf("install = %+v, %v", res, err)
	}
}

// TestInstallPassesOverAHeldStoreOfAPull installs an image pulled from a registry again into the
// slot that holds it, though no entry boots it any more: the pull fetches the UKI alone, and the
// install writes no partition.
func TestInstallPassesOverAHeldStoreOfAPull(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	l := newLab(t, old)
	if _, err := l.install(img); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(l.esp, esp.LinuxDir, "chalkos_2+3.efi"))

	host, served := ocitest.ServedBlobs(t)
	oh := ociimage.Header{ImageID: "chalkos", RootHash: hex.EncodeToString(img.Root), Architecture: "x86-64", Platform: "metal"}
	contract, err := ocitest.Contract().Tar()
	if err != nil {
		t.Fatal(err)
	}
	oci, err := ociimage.Build(oh, nil,
		ociimage.BytesBlob(ociimage.StoreType, img.Store),
		ociimage.BytesBlob(ociimage.HashTreeType, img.HashTree),
		ociimage.BytesBlob(ociimage.UKIType, img.UKI),
		ociimage.BytesBlob(ociimage.BootLoaderType, []byte("boot loader")),
		ociimage.BytesBlob(ociimage.ContractType, contract))
	if err != nil {
		t.Fatal(err)
	}
	ref := ocitest.Push(t, oci, host+"/lab/node-metal:v1")
	clear(l.writes)
	served.Clear()
	h := img.header
	pull, err := ociimage.NewPull(context.Background(), ref, []ociimage.Source{{Auth: authn.Anonymous, Insecure: true}}, oh, []ociimage.Part{
		{MediaType: ociimage.StoreType, Part: h.Store},
		{MediaType: ociimage.HashTreeType, Part: h.Verity},
		{MediaType: ociimage.UKIType, Part: h.UKI},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer pull.Close()
	if res, err := l.node.Install(context.Background(), h, pull); err != nil || res.Entry == "" {
		t.Fatalf("install = %+v, %v", res, err)
	}
	if len(l.writes) != 0 {
		t.Errorf("wrote partitions %v", l.writes)
	}
	for what, data := range map[string][]byte{"store": img.Store, "hash tree": img.HashTree} {
		if _, ok := served.Load("sha256:" + hex.EncodeToString(upgradetest.Sum(data))); ok {
			t.Errorf("the %s was fetched", what)
		}
	}
	if _, ok := served.Load("sha256:" + hex.EncodeToString(upgradetest.Sum(img.UKI))); !ok {
		t.Error("the UKI was not fetched")
	}
}

// TestInstallRefusesAStreamGoingOnAfterTheUKI refuses a stream with bytes after the UKI, or whose
// read after the UKI fails.
func TestInstallRefusesAStreamGoingOnAfterTheUKI(t *testing.T) {
	old, img := newImage(t, "a", 3), newImage(t, "b", 3)
	for tail, want := range map[io.Reader]string{
		strings.NewReader("x"):                           "the stream goes on after the UKI",
		iotest.ErrReader(errors.New("connection reset")): "receive the UKI: connection reset",
	} {
		l := newLab(t, old)
		if _, err := l.node.Install(context.Background(), img.header, io.MultiReader(img.Stream(), tail)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("install = %v, want %q", err, want)
		}
	}
}
