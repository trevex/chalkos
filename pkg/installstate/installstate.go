// Package installstate is what an install leaves on STATE, and whether STATE holds an installed
// node: the node's credentials and trust, its config slot and the installed marker. chalkd's
// installer writes it onto the node's disk; chalkctl node state writes it into the directory a
// container of the container platform mounts as /state.
package installstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/config/slot"
	"github.com/chalkos-dev/chalkos/pkg/fencefile"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/trustlists"
)

// marker is the file below STATE whose presence makes the node installed. An install writes it
// last: until it is there, the node is not installed and the install runs again.
const marker = "installed"

// ConfigDir is STATE's directory of the config slots, one per image by its root hash.
const ConfigDir = "config"

// Dir is STATE's directory of chalkd's credentials and trust, open to root alone; the files below
// are in it.
const Dir = "chalkd"

// NodeCertificateFile holds the node's chain and key; CAFile the certificates of the cluster CAs the
// node trusts, a bundle, as containerd and the registry read it; TrustFile the node's cluster, its
// node issuers and the signed lists, as TrustJSON makes it.
const (
	NodeCertificateFile = "node.pem"
	CAFile              = "ca.crt"
	TrustFile           = "trust.json"
)

// Installed reports whether STATE, mounted at stateDir, holds the installed marker. Only a
// marker that does not exist means not installed; any other error is returned, so callers
// never take an unreadable STATE for an empty one.
func Installed(stateDir string) (bool, error) {
	_, err := os.Stat(filepath.Join(stateDir, marker))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, fmt.Errorf("check whether the node is installed: %w", err)
	}
}

// MarkInstalled writes the installed marker, which holds when it was written.
func MarkInstalled(stateDir string, now time.Time) error {
	return atomicfile.WriteFile(filepath.Join(stateDir, marker), []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o644)
}

// Files are what makes a machine a node, as STATE holds them.
type Files struct {
	// NodeFile is chalkd/node.pem: the node certificate, the node issuer's and the key, as
	// NodeFile makes it.
	NodeFile []byte
	// CA is chalkd/ca.crt: the cluster CAs, PEM.
	CA []byte
	// Trust is chalkd/trust.json, as TrustJSON makes it; empty writes none.
	Trust []byte
	// Fence is the fence STATE starts with; nil writes none.
	Fence *fencefile.Record
	// Config is the config slot of the image the node boots, with the identity.
	Config slot.Stored
}

// WriteIdentity writes f to STATE at stateDir: chalkd/, which holds the node's key, open to
// root alone, and the config slot of the image whose store has the root hash.
func WriteIdentity(stateDir string, f Files, rootHash []byte) error {
	chalkdDir := filepath.Join(stateDir, Dir)
	if err := os.MkdirAll(chalkdDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(chalkdDir, 0o700); err != nil {
		return err
	}
	type file struct {
		path string
		data []byte
		perm fs.FileMode
	}
	// One file, so the chain and the key are only ever replaced together.
	files := []file{{NodeCertificateFile, f.NodeFile, 0o600}, {CAFile, f.CA, 0o644}}
	if len(f.Trust) > 0 {
		files = append(files, file{TrustFile, f.Trust, 0o644})
	}
	for _, f := range files {
		if err := atomicfile.WriteFile(filepath.Join(chalkdDir, f.path), f.data, f.perm); err != nil {
			return err
		}
	}
	if f.Fence != nil {
		if err := fencefile.Write(stateDir, *f.Fence); err != nil {
			return err
		}
	}
	// The identity is in the slot, so the boot applies it with the documents it came from.
	if err := slot.Write(slot.Dir(filepath.Join(stateDir, ConfigDir), rootHash), f.Config); err != nil {
		return fmt.Errorf("store the config: %w", err)
	}
	return nil
}

// NodeFile is chalkd/node.pem of a node certificate followed by its node issuer's, its key and
// the cluster CAs, all PEM: it refuses a certificate that does not chain through the node issuer
// to the cluster CAs. The node's clock may not be set yet, so dates are not checked.
func NodeFile(certificate, key, ca []byte) ([]byte, error) {
	cred, err := pki.VerifyNode(string(certificate), string(key), string(ca), time.Time{})
	if err != nil {
		return nil, err
	}
	return pki.NodeFile(cred, string(ca))
}

// Trust is trust.json's content for a trust bundle.
func Trust(b *nodev1.TrustBundle) trustlists.File {
	return trustlists.File{
		Cluster: b.GetCluster(), NodeIssuer: string(b.GetNodeIssuer()), Generation: b.GetGeneration(),
		Revocations: signedList(b.GetRevocations()), Retired: signedList(b.GetRetired()),
		CrossSigned: string(b.GetCrossSigned()),
	}
}

// TrustJSON is TrustFile's content for a trust bundle, as chalkd writes it.
func TrustJSON(b *nodev1.TrustBundle) ([]byte, error) {
	data, err := json.MarshalIndent(Trust(b), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func signedList(l *nodev1.SignedList) *trustlists.SignedList {
	if l == nil {
		return nil
	}
	return &trustlists.SignedList{Version: l.Version, List: l.List, Signature: l.Signature}
}
