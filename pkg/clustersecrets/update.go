package clustersecrets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
)

// ErrPartChanged is a save refused because the part of the file a run owns changed since it read
// it: another run of the cluster, or a hand edit, wrote there.
var ErrPartChanged = errors.New("the run's part of the secrets file changed")

// PartChangedError is ErrPartChanged with the store versions the run read and found.
type PartChangedError struct {
	Read, Have uint64
}

func (e *PartChangedError) Error() string {
	return fmt.Sprintf("the secrets file changed since the run read it (store version %d, now %d)", e.Read, e.Have)
}

func (e *PartChangedError) Is(target error) bool { return target == ErrPartChanged }

// runPart is what a run owns of the file: everything a rotation, a revocation, a delivery or a
// bring-up changes. Writers outside a run, as chalkctl client new, change the longest client
// lifetime alone, which Merge takes the maximum of.
type runPart struct {
	CA                 Material             `json:"ca"`
	NodeIssuer         Material             `json:"nodeIssuer"`
	Materials          map[string]*Material `json:"materials"`
	Rotation           *Rotation            `json:"rotation"`
	TrustGeneration    uint64               `json:"trustGeneration"`
	Revocations        SignedList           `json:"revocations"`
	Retired            SignedList           `json:"retired"`
	PendingRevocations []PendingRevocation  `json:"pendingRevocations"`
	Initialized        *Initialized         `json:"initialized"`
}

func (s Secrets) runPart() runPart {
	return runPart{s.CA, s.NodeIssuer, s.Materials, s.Rotation, s.TrustGeneration, s.Revocations, s.Retired, s.PendingRevocations, s.Initialized}
}

// Part is the digest of what a run owns in s.
func Part(s Secrets) string {
	data, _ := json.Marshal(s.runPart())
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Merge is fresh, the file as it is now, with run's part written into it; read is Part of the
// copy the run last loaded, and readVersion its store version. It refuses with a
// *PartChangedError when fresh's part is not what the run read any more. The store version is
// fresh's; the writer moves it on. The longest client lifetime is merged by its maximum, as a
// client issued meanwhile may have raised it.
func Merge(fresh, run Secrets, read string, readVersion uint64) (Secrets, error) {
	if Part(fresh) != read {
		return Secrets{}, &PartChangedError{Read: readVersion, Have: fresh.StoreVersion}
	}
	out, err := fresh.Clone()
	if err != nil {
		return Secrets{}, err
	}
	mine, err := run.Clone()
	if err != nil {
		return Secrets{}, err
	}
	out.CA, out.NodeIssuer, out.Materials, out.Rotation = mine.CA, mine.NodeIssuer, mine.Materials, mine.Rotation
	out.TrustGeneration, out.Revocations, out.Retired = mine.TrustGeneration, mine.Revocations, mine.Retired
	out.PendingRevocations, out.Initialized = mine.PendingRevocations, mine.Initialized
	out.LongestClientLifetime = max(out.LongestClientLifetime, mine.LongestClientLifetime)
	return out, nil
}

// Codec decodes and encodes a secrets file: plain JSON, age or SOPS with a command's identities.
// Update calls Decode before Encode, so a codec may keep what Decode read for Encode, as SOPS
// patches the ciphertext it read.
type Codec interface {
	Decode(data []byte) (Secrets, error)
	Encode(s Secrets) ([]byte, error)
}

// JSONCodec is the codec of a plaintext secrets file.
type JSONCodec struct{}

func (JSONCodec) Decode(data []byte) (Secrets, error) { return ReadJSON(data) }
func (JSONCodec) Encode(s Secrets) ([]byte, error)    { return s.Encode() }

// Rotating reports whether the file records a rotation.
func (s Secrets) Rotating() bool { return s.Rotation != nil }

// Wait is how a command waits for the secrets file's lock while another command holds it:
// Waiting, when set, is called once when it has to wait, and the wait ends with Ctx.
type Wait struct {
	Ctx     context.Context
	Waiting func()
}

// Written is a Codec that acts once the file is written, while the lock is held, as on the files
// that go with the secrets file, such as its public half.
type Written interface {
	Written(s Secrets) error
}

// Update locks path, waiting for another writer as w says, decodes it, lets change edit it,
// encodes and replaces it, and unlocks: a writer holds the lock for one write, so other commands
// write between its saves. A codec that is Written acts on what was written before
// the lock is released. The file's previous version is kept as Replace keeps it, unless the file
// records a rotation: it then stays the one from before the rotation, as Overwrite leaves it. A
// change that returns an error leaves the file as it is.
func Update(w Wait, path string, codec Codec, change func(*Secrets) error) error {
	lock, err := lockFileWait(w, path)
	if err != nil {
		return err
	}
	defer lock.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read the secrets file: %w", err)
	}
	s, err := codec.Decode(data)
	if err != nil {
		return err
	}
	rotating := s.Rotating()
	if err := change(&s); err != nil {
		return err
	}
	out, err := codec.Encode(s)
	if err != nil {
		return err
	}
	// The lock keeps other commands out, but not an editor or a checkout, whose change made while
	// the file was encoded would be lost.
	if again, err := os.ReadFile(path); err != nil {
		return fmt.Errorf("read the secrets file again before replacing it: %w", err)
	} else if !bytes.Equal(again, data) {
		return ErrChanged
	}
	write := Replace
	if rotating {
		write = Overwrite
	}
	err = write(path, out, 0o600)
	if _, unsynced := errors.AsType[*UnsyncedError](err); err != nil && !unsynced {
		return err
	}
	// A file written whose directory was not synced is written all the same.
	if after, ok := codec.(Written); ok {
		if werr := after.Written(s); werr != nil {
			return werr
		}
	}
	return err
}

// ReadLocked reads and decodes the file at path under its lock, waiting for a writer that holds
// it as w says, so it never reads a write half done by another process's Update.
func ReadLocked(w Wait, path string, codec Codec) (Secrets, error) {
	lock, err := lockFileWait(w, path)
	if err != nil {
		return Secrets{}, err
	}
	defer lock.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		return Secrets{}, fmt.Errorf("read the secrets file: %w", err)
	}
	return codec.Decode(data)
}

// lockFileWait takes the lock of lockFile, waiting while another command holds it: it calls
// w.Waiting once when it has to, and gives up with w.Ctx's error once that ends first.
func lockFileWait(w Wait, path string) (*os.File, error) {
	lock, err := lockFile(path)
	if !errors.Is(err, ErrLocked) {
		return lock, err
	}
	if w.Waiting != nil {
		w.Waiting()
	}
	name := path
	if real, err := filepath.EvalSymlinks(path); err == nil {
		name = real
	}
	ctx := w.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	lock, err = atomicfile.LockContext(ctx, name+".lock", 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock the secrets file: %w", err)
	}
	return lock, nil
}
