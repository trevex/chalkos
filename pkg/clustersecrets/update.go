package clustersecrets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// ErrPartChanged is a save refused because the part of the file a run owns changed since it read
// it: another run of the same cluster, or a hand edit, wrote there.
var ErrPartChanged = errors.New("the run's part of the secrets file changed")

// PartChangedError is ErrPartChanged with the cluster ("" for the OS CA's part) and the store
// versions the run read and found.
type PartChangedError struct {
	Cluster    string
	Read, Have uint64
}

func (e *PartChangedError) Error() string {
	part := "the OS CA"
	if e.Cluster != "" {
		part = "cluster " + e.Cluster
	}
	return fmt.Sprintf("%s changed since this rotation read it (store version %d → %d)", part, e.Read, e.Have)
}

func (e *PartChangedError) Is(target error) bool { return target == ErrPartChanged }

// osCAPart is what a run of the OS CA's rotation owns of the file: the OS CA, the OS CAs accepted
// besides it, its rotation record and every cluster's node CA, which it signs anew. Commands that
// hold every cluster's lock, the OS CA's rotation and node revoke among them, also own the trust
// generation, the lists signed with the OS CA and the longest client lifetime.
type osCAPart struct {
	OSCA            pki.CertKey         `json:"osCA"`
	Accepted        Accepted            `json:"accepted"`
	Rotation        *Rotation           `json:"rotation"`
	NodeCAs         map[string]Material `json:"nodeCAs"`
	TrustGeneration uint64              `json:"trustGeneration"`
	Revocations     SignedList          `json:"revocations"`
	Retired         SignedList          `json:"retired"`
	ClientLifetime  Lifetime            `json:"longestClientLifetime"`
}

func (s Secrets) osCAPart() osCAPart {
	p := osCAPart{
		OSCA: s.OSCA, Accepted: s.Accepted, Rotation: s.Rotation, NodeCAs: map[string]Material{},
		TrustGeneration: s.TrustGeneration, Revocations: s.Revocations, Retired: s.Retired,
		ClientLifetime: s.LongestClientLifetime,
	}
	for name, c := range s.Clusters {
		if c != nil {
			p.NodeCAs[name] = c.NodeCA
		}
	}
	return p
}

// Part is the digest of what a run of the cluster owns in s: the cluster's entry, or for "" (the
// core part) the OS CA, the OS CAs accepted, the top-level rotation, every node CA, the trust
// generation, the lists and the longest client lifetime.
func Part(s Secrets, cluster string) string {
	var part any = s.osCAPart()
	if cluster != "" {
		part = s.Clusters[cluster]
	}
	data, _ := json.Marshal(part)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Merge is fresh, the file as it is now, with run's part for the cluster written into it; read
// is Part of the copy the run last loaded, and readVersion its store version. It refuses with a
// *PartChangedError when fresh's part is not what the run read any more. The store version is
// fresh's; the writer moves it on. A cluster's run that moved the trust generation, as a node CA's
// rotation does, takes it past fresh's when fresh's is lower: rotations of other clusters may have
// moved it meanwhile, and the file's generation is never below one a node was given. The longest
// client lifetime is merged by its maximum alike, as a client issued meanwhile may have raised it.
func Merge(fresh, run Secrets, cluster, read string, readVersion uint64) (Secrets, error) {
	if Part(fresh, cluster) != read {
		return Secrets{}, &PartChangedError{Cluster: cluster, Read: readVersion, Have: fresh.StoreVersion}
	}
	out, err := fresh.Clone()
	if err != nil {
		return Secrets{}, err
	}
	mine, err := run.Clone()
	if err != nil {
		return Secrets{}, err
	}
	if cluster != "" {
		if mine.Clusters[cluster] == nil {
			delete(out.Clusters, cluster)
			return out, nil
		}
		if out.Clusters == nil {
			out.Clusters = map[string]*Cluster{}
		}
		out.Clusters[cluster] = mine.Clusters[cluster]
		out.TrustGeneration = max(out.TrustGeneration, mine.TrustGeneration)
		out.LongestClientLifetime = max(out.LongestClientLifetime, mine.LongestClientLifetime)
		return out, nil
	}
	out.OSCA, out.Accepted, out.Rotation = mine.OSCA, mine.Accepted, mine.Rotation
	out.TrustGeneration, out.Revocations, out.Retired = mine.TrustGeneration, mine.Revocations, mine.Retired
	out.LongestClientLifetime = max(out.LongestClientLifetime, mine.LongestClientLifetime)
	for _, name := range slices.Sorted(maps.Keys(out.Clusters)) {
		if c := mine.Clusters[name]; c != nil && out.Clusters[name] != nil {
			out.Clusters[name].NodeCA = c.NodeCA
		}
	}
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

// Rotating reports whether the file records a rotation, of the OS CA or of any cluster.
func (s Secrets) Rotating() bool {
	if s.Rotation != nil {
		return true
	}
	for _, c := range s.Clusters {
		if c != nil && c.Rotation != nil {
			return true
		}
	}
	return false
}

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
// encodes and replaces it, and unlocks: a writer holds the lock for one write, so commands of
// other clusters write between its saves. A codec that is Written acts on what was written before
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
