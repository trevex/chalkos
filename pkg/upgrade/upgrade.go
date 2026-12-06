// Package upgrade installs a new image into the node's inactive store slot, where it is staged,
// and activates it, which makes it the next boot. systemd-boot counts its boots by the tries in
// the UKI's name until the boot is found healthy and blessed, and falls back to the running image
// once the tries are used up.
//
// The node keeps no state of its own: the slots' partition UUIDs and labels and the UKIs on the
// ESP say what is installed, staged and active. Each step can be stopped at any point and run
// again, and at every point the disk boots the running image, or the new one with all its tries.
// The running slot and its UKI are never written. Install retires the inactive slot, writes and
// checks the store and the UKI and stages them; Activate renames the staged UKI so that it boots
// next; Upgrade runs both. Rollback makes the image before an upgrade boot next again while the
// inactive slot still holds it.
//
// An image is its store's root hash; nothing compares versions. systemd-boot orders chalkos's
// entries by their IDs alone, the highest generation first, as every UKI's os-release names the
// same image ID and an empty IMAGE_VERSION.
//
// The installer shares CheckUKI, CheckSecureBoot and storeslot.Writer.
// docs/how-it-works/node/upgrades.md describes the steps.
package upgrade

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/esp"
	"github.com/chalkos-dev/chalkos/pkg/storage/gpt"
	"github.com/chalkos-dev/chalkos/pkg/storage/hostops"
	"github.com/chalkos-dev/chalkos/pkg/storeslot"
	"github.com/chalkos-dev/chalkos/pkg/tool"
	"github.com/chalkos-dev/chalkos/pkg/uki"
)

// Node is the running node an upgrade changes.
type Node struct {
	Run tool.Runner
	// Ops opens and mounts the store an upgrade checks.
	Ops hostops.Ops
	// Disk is the boot disk's device.
	Disk string
	// ESP is where the ESP is mounted, EFIVars where efivarfs is, and Cmdline the running kernel's
	// command line.
	ESP, EFIVars, Cmdline string
	// OSRelease is the running image's os-release.
	OSRelease map[string]string
	// Architecture is the node's, as images name theirs.
	Architecture string
	// OpenPartition opens a partition of the boot disk.
	OpenPartition func(p gpt.Partition, write bool) (storeslot.PartitionFile, error)
	// TableLock, when set, is held while the boot disk's partition table is read or changed:
	// chalkd's storage changes take it too.
	TableLock sync.Locker
	// LockWait is how long a read or change of the partition table waits for the disk's lock
	// while another program holds it; 30 seconds when zero.
	LockWait time.Duration
	// Change, when set, is called before each change to the disk, the ESP or the firmware's
	// variables; its error stops the upgrade there.
	Change func(what string) error
	// CheckStore, when set, checks the image before it becomes the next boot: Install mounts the
	// written store read-only through dm-verity at StoreMount and passes it. When the check fails,
	// the slot stays retired and the running image stays the next boot.
	CheckStore func(Store) error
	StoreMount string
	// ESPSpace, when set, replaces reading the ESP's free space.
	ESPSpace func(dir string) (esp.Space, error)
	// CheckStaged, when set, checks the image Activate makes the next boot once the image staged
	// is the one asked for, before the UKI or the slot is checked and anything changes, such as
	// chalkd checking that STATE keeps the image's config. Its error refuses the activation.
	CheckStaged func(rootHash []byte) error
}

func (n *Node) change(what string) error {
	if n.Change == nil {
		return nil
	}
	return n.Change(what)
}

// Result is what an upgrade did.
type Result struct {
	// AlreadyInstalled is set when the node runs the image already, and nothing changed.
	AlreadyInstalled bool
	// AlreadyStaged is set when the inactive slot held the image already, staged or active, so its
	// store and UKI were not written again; Install checked it again unless it is the known-good
	// image, and Activate changed nothing when it is active.
	AlreadyStaged bool
	// Entry is the image's UKI on the ESP: the one that boots it from the next boot on while it is
	// active, its staged name while it is not.
	Entry string
	// Active is set when the image boots next.
	Active bool
	// Wrote is set when the store was written; it is not when the slot held it already.
	Wrote bool
}

// StagedRetiredError is the error of an install that found its image in the inactive slot
// already, staged or active, checked it again and retired it, as the check failed: the slot holds
// no image any more. Err is the check's error.
type StagedRetiredError struct{ Err error }

func (e *StagedRetiredError) Error() string { return e.Err.Error() }

func (e *StagedRetiredError) Unwrap() error { return e.Err }

// CheckError is a refusal of the image by CheckStore, as opposed to a failure to mount the store
// it checks or to read the UKI that names the store's system. Err is the refusal.
type CheckError struct{ Err error }

func (e *CheckError) Error() string { return e.Err.Error() }

func (e *CheckError) Unwrap() error { return e.Err }

// RefusalError is a refusal of Install, Activate or Rollback: of the image, of its header or of a
// UKI, of what the ESP stages or boots next, or of a slot too small, as opposed to a failure to
// read or change the disk or the ESP, which a node fixes rather than a client. Err is the refusal.
type RefusalError struct{ Err error }

func (e *RefusalError) Error() string { return e.Err.Error() }

func (e *RefusalError) Unwrap() error { return e.Err }

// refused is err as a RefusalError.
func refused(err error) error { return &RefusalError{Err: err} }

// StagedError is the error of an Upgrade whose activation failed once Install staged the image:
// the image stays staged, as Result, Install's, says. Err is the activation's error.
type StagedError struct {
	Result Result
	Err    error
}

func (e *StagedError) Error() string {
	return fmt.Sprintf("the image is staged as %s, but its activation failed: %v", e.Result.Entry, e.Err)
}

func (e *StagedError) Unwrap() error { return e.Err }

// Upgrade installs the image as Install does and activates it as Activate does, unless the node
// runs it or it boots next already. An activation that fails leaves the image staged, which the
// error, a StagedError, says.
func (n *Node) Upgrade(ctx context.Context, h Header, stream io.Reader) (Result, error) {
	res, err := n.Install(ctx, h, stream)
	if err != nil || res.AlreadyInstalled || res.Active {
		return res, err
	}
	a, err := n.Activate(ctx, h.RootHash)
	if err != nil {
		return Result{}, &StagedError{Result: res, Err: err}
	}
	res.Entry, res.Active = a.Entry, true
	return res, nil
}

// Install installs the image whose store, hash tree and UKI the stream holds, in that order, into
// the inactive slot and stages it there, for Activate to make it the next boot. Everything is
// checked before the slot is retired, except what only the received image tells; the slot stays
// retired until that passed. An image the slot holds already, staged or active, is checked again
// and stays as it is. A refusal is a RefusalError, a refusal of the check a CheckError; other
// errors failed to receive the image or to read or change the disk or the ESP.
func (n *Node) Install(ctx context.Context, h Header, stream io.Reader) (Result, error) {
	if err := h.Validate(); err != nil {
		return Result{}, refused(err)
	}
	if h.BootLoader.Size != 0 {
		return Result{}, refused(errors.New("an upgrade leaves the boot loader as it is; the image must not bring one"))
	}
	if h.Architecture != n.Architecture {
		return Result{}, refused(fmt.Errorf("the image is built for %s, this machine for %s", h.Architecture, n.Architecture))
	}
	running, err := uki.RunningHash(n.Cmdline)
	if err != nil {
		return Result{}, err
	}
	for _, field := range []struct{ name, image, node string }{
		{"image ID", h.ImageID, n.OSRelease["IMAGE_ID"]},
		{"platform", h.Platform, n.OSRelease["CHALKOS_PLATFORM"]},
	} {
		if field.node == "" {
			return Result{}, fmt.Errorf("the running image names no %s", field.name)
		}
		if field.image != field.node {
			return Result{}, refused(fmt.Errorf("the image's %s is %s, the node's %s", field.name, field.image, field.node))
		}
	}
	if bytes.Equal(h.RootHash, running) {
		return Result{AlreadyInstalled: true}, nil
	}
	inactive, err := n.inactiveSlot(ctx, running)
	if err != nil {
		return Result{}, err
	}
	all, err := esp.Entries(n.ESP)
	if err != nil {
		return Result{}, err
	}
	booted, err := Booted(all, n.EFIVars, running)
	if err != nil {
		return Result{}, err
	}
	// Names placed by hand or corrupted, such as chalkos_5a.efi or chalkos_7+2147483648.efi, whose
	// ID is the whole name, may sort above the new entry.
	if err := checkNames(all, h.ImageID, booted, func(e esp.Entry) bool { return retired(e, h.ImageID, booted, running) }); err != nil {
		return Result{}, refused(err)
	}
	// Pick the generation before the retirement removes entries, so the new entry never reuses the
	// ID of one the node booted.
	generation, err := esp.NextStagedGeneration(n.ESP, all, h.ImageID)
	if err != nil {
		return Result{}, err
	}
	// The image boots next already, as after an upgrade without a reboot. The check runs again: the
	// upgrade brings the config the image boots with, which replaces the one staged with it.
	if staged, ok := esp.StagedEntry(all, h.ImageID, booted); ok && bytes.Equal(staged.RootHash, h.RootHash) && inactive.Holds(h.RootHash) {
		// The node's known-good image boots with the config it last ran: the caller refuses other
		// config for it, and nothing is checked or written again.
		if !KnownGood(staged, booted) {
			if err := n.recheck(ctx, h, inactive, staged, all, booted, running, true); err != nil {
				return Result{}, err
			}
		}
		return Result{AlreadyStaged: true, Entry: staged.File, Active: true}, nil
	}
	// The image is staged already, as an upgrade that stopped before the activation leaves it. It is
	// checked again likewise, and stays staged.
	staged, ok, err := esp.Staged(n.ESP, h.ImageID)
	if err != nil {
		return Result{}, err
	}
	if ok && bytes.Equal(staged.RootHash, h.RootHash) && inactive.Holds(h.RootHash) {
		if err := n.recheck(ctx, h, inactive, staged, all, booted, running, false); err != nil {
			return Result{}, err
		}
		return Result{AlreadyStaged: true, Entry: staged.File}, nil
	}
	// UKIs of other images on the ESP, such as a rescue system's, are left alone; a UKI is of the
	// image its os-release names, or one that cannot be read of the image its name gives.
	entries := slices.DeleteFunc(slices.Clone(all), func(e esp.Entry) bool { return !ofImage(e, h.ImageID) })
	// Until the running image's boot is found good, the image it falls back to must stay.
	if booted.TriesLeft >= 0 {
		for _, e := range entries {
			// A UKI that cannot be read boots no image to fall back to.
			if fallsBackTo(e, booted, running) {
				return Result{}, refused(fmt.Errorf("the boot of %s has not been found healthy yet; upgrade once it is, as the upgrade replaces %s, which the node falls back to", booted.File, e.File))
			}
		}
	}
	if err := inactive.Fits(h.Image); err != nil {
		return Result{}, refused(err)
	}
	if err := n.fitsESP(all, h, booted, running); err != nil {
		return Result{}, err
	}

	// From here on the steps change the disk: a client that goes away must not kill sfdisk while it
	// writes the partition table. Its stream ends, which stops the upgrade between steps.
	ctx = context.WithoutCancel(ctx)
	if n.CheckStore != nil {
		// A check an earlier upgrade did not finish, as when chalkd was stopped during it, may have
		// left the store it checked open, which keeps the slot's partitions busy for the write.
		if err := n.releaseStore(ctx); err != nil {
			return Result{}, err
		}
	}
	if err := n.retire(ctx, all, h.ImageID, booted, running, inactive); err != nil {
		return Result{}, err
	}
	wrote, err := n.slots().Write(h.Image, inactive, stream)
	if err != nil {
		return Result{}, err
	}
	tmp, err := n.receiveUKI(h, stream)
	// A UKI under its temporary name boots nothing, but takes space on the ESP that the next
	// upgrade needs; once staged it has its staged name, and should this removal fail, the next
	// retirement removes it.
	defer func() {
		if tmp == "" {
			return
		}
		if rerr := os.Remove(tmp); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			log.Printf("remove %s: %v", tmp, rerr)
		}
	}()
	if err == nil && n.CheckStore != nil {
		err = n.checkStore(ctx, h, inactive, tmp)
	}
	var entry string
	if err == nil {
		entry, err = n.stage(ctx, h, inactive, tmp, generation)
	}
	if err != nil {
		return Result{}, err
	}
	log.Printf("installed %s %x into partitions %d and %d; it is staged as %s", h.ImageID, h.RootHash, inactive.Verity.Number, inactive.Data.Number, entry)
	return Result{Entry: entry, Wrote: wrote}, nil
}

// Activate makes the image staged in the inactive slot, by its root hash, boot next. It checks the
// staged UKI again as Install checks a new one, since db and dbx may have changed, and renames it
// to <id>_<generation>+<tries>.efi. Install checked the config before staging; CheckStaged may
// check more. The rename is the only change, so a failed activation leaves the UKI staged and the
// running image boots next. Asked for twice, it answers AlreadyInstalled or AlreadyStaged. It
// refuses without an image staged, or with another staged or booting next. A refusal is a
// RefusalError; other errors failed to read or change the disk or the ESP. The caller keeps
// Install and Rollback from running meanwhile.
func (n *Node) Activate(ctx context.Context, rootHash []byte) (Result, error) {
	running, err := uki.RunningHash(n.Cmdline)
	if err != nil {
		return Result{}, err
	}
	if bytes.Equal(rootHash, running) {
		return Result{AlreadyInstalled: true}, nil
	}
	imageID, all, booted, err := n.bootState(running)
	if err != nil {
		return Result{}, err
	}
	if active, ok := esp.StagedEntry(all, imageID, booted); ok {
		if bytes.Equal(active.RootHash, rootHash) {
			return Result{AlreadyStaged: true, Entry: active.File, Active: true}, nil
		}
		return Result{}, refused(fmt.Errorf("no image is staged: the image %x boots next from %s", active.RootHash, active.File))
	}
	staged, ok, err := esp.Staged(n.ESP, imageID)
	switch {
	case err != nil:
		return Result{}, err
	case !ok:
		return Result{}, refused(errors.New("no image is staged in the inactive slot"))
	case !bytes.Equal(staged.RootHash, rootHash):
		return Result{}, refused(fmt.Errorf("the image staged in the inactive slot is %x, not %x", staged.RootHash, rootHash))
	}
	if n.CheckStaged != nil {
		if err := n.CheckStaged(rootHash); err != nil {
			return Result{}, refused(err)
		}
	}
	// The new entry boots before the others only while their names order them by generation, as
	// Install checked before it staged the image; an entry may have changed since.
	if err := checkNames(all, imageID, booted, nil); err != nil {
		return Result{}, refused(err)
	}
	inactive, err := n.inactiveSlot(ctx, running)
	if err != nil {
		return Result{}, err
	}
	if !inactive.Holds(rootHash) {
		return Result{}, refused(fmt.Errorf("the inactive slot no longer holds the store of %x, which %s boots", rootHash, staged.File))
	}
	path := filepath.Join(n.ESP, esp.LinuxDir, staged.File)
	tries, err := n.checkKeptUKI(path, imageID, rootHash)
	if err != nil {
		return Result{}, err
	}
	// The staged name's generation is above every entry's of the ESP at the time; an entry placed
	// since may name a higher one.
	next, err := esp.NextGeneration(all, imageID)
	if err != nil {
		return Result{}, refused(err)
	}
	name := esp.CountedEntryName(imageID, max(staged.Generation, next), tries)
	if err := esp.Name(n.ESP, path, name, n.Change); err != nil {
		return Result{}, err
	}
	log.Printf("activated %s %x; it boots next as %s", imageID, rootHash, name)
	return Result{Entry: name, Active: true}, nil
}

// Deactivate undoes Activate: the image's entry that boots next goes back under its staged name,
// with the generation it boots by, so the running image boots next again. alreadyInactive is set
// while the image is staged and does not boot next. It refuses with no image staged, or with
// another staged or booting next. The rename is the only change. The caller keeps Install,
// Activate and Rollback from running meanwhile.
func (n *Node) Deactivate(ctx context.Context, rootHash []byte) (alreadyInactive bool, err error) {
	running, err := uki.RunningHash(n.Cmdline)
	if err != nil {
		return false, err
	}
	if bytes.Equal(rootHash, running) {
		return false, refused(fmt.Errorf("the node runs the image %x, which is not staged", rootHash))
	}
	imageID, all, booted, err := n.bootState(running)
	if err != nil {
		return false, err
	}
	if active, ok := esp.StagedEntry(all, imageID, booted); ok {
		if !bytes.Equal(active.RootHash, rootHash) {
			return false, refused(fmt.Errorf("the image %x boots next from %s, not %x", active.RootHash, active.File, rootHash))
		}
		name := esp.StagedName(imageID, active.Generation)
		if err := esp.Name(n.ESP, filepath.Join(n.ESP, esp.LinuxDir, active.File), name, n.Change); err != nil {
			return false, err
		}
		return false, nil
	}
	staged, ok, err := esp.Staged(n.ESP, imageID)
	switch {
	case err != nil:
		return false, err
	case !ok:
		return false, refused(errors.New("no image is staged in the inactive slot"))
	case !bytes.Equal(staged.RootHash, rootHash):
		return false, refused(fmt.Errorf("the image staged in the inactive slot is %x, not %x", staged.RootHash, rootHash))
	}
	return true, nil
}

// slots is the slot writer of the node's boot disk.
func (n *Node) slots() *storeslot.Writer {
	return &storeslot.Writer{Run: n.Run, Disk: n.Disk, OpenPartition: n.OpenPartition, TableLock: n.TableLock, LockWait: n.LockWait, Change: n.Change}
}

// ofImage reports whether the UKI is of the image: its os-release names the image or, when it
// does not parse as a UKI, its name gives a generation of the image. A UKI whose os-release names
// no IMAGE_ID is another system's, which systemd-boot sorts by its ID, such as nixos.
func ofImage(e esp.Entry, imageID string) bool {
	if !e.Readable {
		_, ok, _ := esp.NameGeneration(e.ID, imageID)
		return ok
	}
	return e.ImageID == imageID
}

// retired reports whether the retirement removes the UKI: one of the image that neither the node
// booted nor boots the running store.
func retired(e esp.Entry, imageID string, booted esp.Entry, running []byte) bool {
	return ofImage(e, imageID) && e.ID != booted.ID && !bytes.Equal(e.RootHash, running)
}

// fallsBackTo reports whether the node falls back to the entry e should the booted entry's tries
// run out: another readable entry that is not bad and boots another store than the running one.
func fallsBackTo(e, booted esp.Entry, running []byte) bool {
	return e.ID != booted.ID && !e.Bad() && e.RootHash != nil && !bytes.Equal(e.RootHash, running)
}

// bootState reads the running image's ID, the ESP's entries and the booted one.
func (n *Node) bootState(running []byte) (imageID string, all []esp.Entry, booted esp.Entry, err error) {
	imageID = n.OSRelease["IMAGE_ID"]
	if imageID == "" {
		return "", nil, esp.Entry{}, errors.New("the running image names no image ID")
	}
	if all, err = esp.Entries(n.ESP); err != nil {
		return "", nil, esp.Entry{}, err
	}
	booted, err = Booted(all, n.EFIVars, running)
	return imageID, all, booted, err
}

// inactiveSlot is the boot disk's slot that does not hold the running store.
func (n *Node) inactiveSlot(ctx context.Context, running []byte) (storeslot.Slot, error) {
	parts, err := n.slots().ReadTable(ctx)
	if err != nil {
		return storeslot.Slot{}, err
	}
	_, inactive, err := slots(parts, running)
	return inactive, err
}

// checkNames refuses an entry of the image, or the booted one, that skip leaves and whose name
// chalkd would not give it: a new entry boots before the others only while their names order them
// by generation.
func checkNames(all []esp.Entry, imageID string, booted esp.Entry, skip func(esp.Entry) bool) error {
	for _, e := range all {
		if skip != nil && skip(e) || !ofImage(e, imageID) && e.ID != booted.ID {
			continue
		}
		if err := misnamed(e, imageID); err != nil {
			return err
		}
	}
	return nil
}

// misnamed is the error of an entry an upgrade or a rollback leaves on the ESP whose name chalkd
// would not give it: the next generation might not boot before it.
func misnamed(e esp.Entry, imageID string) error {
	if esp.EntryGeneration(e.ID, imageID) != 0 {
		return nil
	}
	return fmt.Errorf("%s on the ESP is not named %s_<generation>.efi with a generation from 1 on and no leading zeros, so the next generation might not boot before it; reinstall the node, or rename the entry", e.File, imageID)
}

// recheck checks the image the inactive slot holds, staged or active, as an upgrade checks one it
// writes. When the check fails, the slot and the UKI are retired and the error is a
// StagedRetiredError, holding a CheckError when CheckStore refused the image; when the retirement
// fails too, the image stays and the error says so. While the running image's boot has not been
// found healthy, an active image is not retired: the node falls back to it.
func (n *Node) recheck(ctx context.Context, h Header, slot storeslot.Slot, staged esp.Entry, all []esp.Entry, booted esp.Entry, running []byte, active bool) error {
	if n.CheckStore == nil {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	if err := n.releaseStore(ctx); err != nil {
		return err
	}
	err := n.checkStore(ctx, h, slot, filepath.Join(n.ESP, esp.LinuxDir, staged.File))
	if err == nil {
		return nil
	}
	// Until the running image's boot is found healthy, the active image may be the one the node
	// falls back to, so it stays.
	if active && booted.TriesLeft >= 0 {
		return err
	}
	if rerr := n.retire(ctx, all, h.ImageID, booted, running, slot); rerr != nil {
		where := "which is still staged"
		if active {
			where = "which still boots next"
		}
		return errors.Join(err, fmt.Errorf("retire the image in the inactive slot, %s: %w", where, rerr))
	}
	return &StagedRetiredError{Err: err}
}

// retiring lists the files on the ESP that the retirement removes. Every file under a staged name
// goes, also one that is no UKI of the image: the slot it would boot is retired.
func (n *Node) retiring(entries []esp.Entry, imageID string, booted esp.Entry, running []byte) ([]string, error) {
	remove, err := esp.Unnamed(n.ESP, "")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if retired(e, imageID, booted, running) {
			remove = append(remove, e.File)
		}
	}
	return remove, nil
}

// fitsESP refuses an image whose UKI the ESP has no room for once the retirement removed its
// files, before the retirement removes the image the node could roll back to. A node's ESP keeps
// the size its install laid out, which a later image's UKI may outgrow.
func (n *Node) fitsESP(entries []esp.Entry, h Header, booted esp.Entry, running []byte) error {
	remove, err := n.retiring(entries, h.ImageID, booted, running)
	if err != nil {
		return err
	}
	spaceOf := n.ESPSpace
	if spaceOf == nil {
		spaceOf = esp.SpaceOf
	}
	space, err := spaceOf(n.ESP)
	if err != nil {
		return err
	}
	if err := esp.Fits(n.ESP, space, h.UKI.Size, remove); err != nil {
		return refused(err)
	}
	return nil
}

// retire removes every UKI of the image but those booting the running store, along with UKIs an
// upgrade left half written and the staged one, and then makes the inactive slot one nothing
// finds.
func (n *Node) retire(ctx context.Context, entries []esp.Entry, imageID string, booted esp.Entry, running []byte, slot storeslot.Slot) error {
	remove, err := n.retiring(entries, imageID, booted, running)
	if err != nil {
		return err
	}
	if err := esp.Remove(n.ESP, remove, n.Change); err != nil {
		return err
	}
	return n.slots().Retire(ctx, slot)
}

// receiveUKI writes the UKI to the ESP under a name systemd-boot ignores and checks it. It
// returns the file, also when it fails once the file may exist.
func (n *Node) receiveUKI(h Header, stream io.Reader) (string, error) {
	if err := n.change("write the UKI"); err != nil {
		return "", err
	}
	tmp, err := esp.Temporary(n.ESP, h.RootHash)
	if err != nil {
		return "", err
	}
	if _, err := ReceiveUKI(tmp, h, stream, n.EFIVars); err != nil {
		return tmp, err
	}
	if err := ExpectEnd(stream, "UKI"); err != nil {
		return tmp, err
	}
	return tmp, nil
}

// ExpectEnd checks that the stream ends after its last part, named last. A stream that goes on,
// or fails at its end, such as a pull whose last flavor is longer than the header says, is refused.
func ExpectEnd(stream io.Reader, last string) error {
	extra, err := io.Copy(io.Discard, io.LimitReader(stream, 1))
	if err != nil {
		return fmt.Errorf("receive the %s: %w", last, err)
	}
	if extra > 0 {
		return refused(fmt.Errorf("the stream goes on after the %s", last))
	}
	return nil
}

// stage makes the slot hold the image as systemd finds it and gives the UKI its staged name, which
// systemd-boot ignores: nothing boots the slot until Activate renames the UKI.
func (n *Node) stage(ctx context.Context, h Header, slot storeslot.Slot, tmp string, generation uint64) (string, error) {
	if err := n.slots().Activate(ctx, slot, h.Image); err != nil {
		return "", err
	}
	name := esp.StagedName(h.ImageID, generation)
	if err := esp.Name(n.ESP, tmp, name, n.Change); err != nil {
		return "", err
	}
	return name, nil
}

// slots finds the boot disk's two store slots, pairing verity and data partitions in disk order,
// and tells the one holding the running image from the other.
func slots(parts []gpt.Partition, running []byte) (booted, inactive storeslot.Slot, err error) {
	pairs, err := storeslot.StoreSlots("the boot disk", parts)
	if err != nil {
		return storeslot.Slot{}, storeslot.Slot{}, err
	}
	dataUUID, verityUUID := storeslot.PartitionUUIDs(running)
	for i, s := range pairs {
		if !s.Holds(running) {
			continue
		}
		other := pairs[1-i]
		for _, uuid := range []string{other.Data.UUID, other.Verity.UUID} {
			if uuid == dataUUID || uuid == verityUUID {
				return storeslot.Slot{}, storeslot.Slot{}, fmt.Errorf("the inactive slot carries the running store's partition UUID %s; which partition the node runs is unknown", uuid)
			}
		}
		return s, other, nil
	}
	return storeslot.Slot{}, storeslot.Slot{}, errors.New("no slot of the boot disk holds the running image's store")
}
