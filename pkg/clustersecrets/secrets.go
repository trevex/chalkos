// Package clustersecrets holds the fleet's secrets file: core material (the OS CA, the recovery
// secret, the age recipients), each cluster's node CA and the materials its images declare, the
// rotation of what it holds, and how a command locks the file and replaces it, keeping its
// previous version.
package clustersecrets

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"

	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
)

// Version is the only version of the secrets file this package reads and writes.
const Version = 4

// VersionError is a secrets file of another version than this package reads.
type VersionError struct{ Got int }

func (e *VersionError) Error() string {
	return fmt.Sprintf("version %d is not supported; chalkos reads version %d only, so generate new secrets with chalkctl gen secrets", e.Got, Version)
}

// Secrets is the fleet's secrets file. Core material is top-level: the OS CA, the recovery
// secret and the age recipients. Each cluster of the fleet has its node CA, the materials its
// images declare and its revocations to refresh under clusters.
type Secrets struct {
	Version int `json:"version"`
	// StoreVersion moves on with every write of the file, so a node's materials say which version
	// they were cut from.
	StoreVersion uint64 `json:"storeVersion"`
	// OSCA is the root every node and client of chalkd trusts. It issues client certificates and
	// the node CAs, and never leaves the secrets file with its key.
	OSCA pki.CertKey `json:"osCA"`
	// Accepted holds the OS CAs still trusted besides OSCA while it rotates.
	Accepted Accepted `json:"accepted,omitzero"`
	// RecoverySecret is what each node's recovery key is derived from.
	RecoverySecret []byte `json:"recoverySecret"`
	// Recipients are the age recipients an encrypted secrets file is encrypted to. They are kept
	// inside it, where nobody without its key can change them, so a command that changes the
	// file encrypts it to them again.
	Recipients []string `json:"recipients,omitempty"`
	// TrustGeneration moves on with every change of what nodes trust or refuse: each phase of an
	// OS CA or node CA rotation, a node CA change and a list update. Nodes report the generation
	// they hold, so chalkctl refuses a copy of the file older than theirs.
	TrustGeneration uint64 `json:"trustGeneration"`
	// Revocations are the cutoffs before which certificates of a name are refused, Retired the
	// names never issued again; both signed with the OS CA.
	Revocations SignedList `json:"revocations"`
	Retired     SignedList `json:"retired"`
	// LongestClientLifetime is the longest validity of a client certificate issued from the file:
	// a cutoff is pruned only once every certificate it refuses has expired.
	LongestClientLifetime Lifetime `json:"longestClientLifetime,omitzero"`
	// Rotation records the rotation of the OS CA that runs, if one does; each cluster records its
	// own.
	Rotation *Rotation `json:"rotation,omitempty"`
	// Clusters hold each cluster's secrets by the cluster's name.
	Clusters map[string]*Cluster `json:"clusters,omitempty"`
}

// Public is the public half of the secrets file, secrets.pub.json: the certificates of the OS CA,
// of each cluster's node CA and of each cluster's x509-ca materials. The osCA of mkImage and
// mkImages names it to bake the OS CA into images.
type Public struct {
	Version  int                      `json:"version"`
	OSCA     pki.CertKey              `json:"osCA"`
	Clusters map[string]PublicCluster `json:"clusters,omitempty"`
}

// PublicCluster is a cluster's part of the public half: its node CA's certificate and its x509-ca
// materials' certificates by name.
type PublicCluster struct {
	NodeCA    string            `json:"nodeCA"`
	Materials map[string]string `json:"materials,omitempty"`
}

// ReadPublic decodes secrets.pub.json.
func ReadPublic(data []byte) (Public, error) {
	var p Public
	if err := json.Unmarshal(data, &p); err != nil {
		return Public{}, fmt.Errorf("parse the public secrets file: %w", err)
	}
	if p.Version != Version {
		return Public{}, fmt.Errorf("the public secrets file is version %d; chalkos reads version %d only", p.Version, Version)
	}
	if _, err := pki.ParseCertificate([]byte(p.OSCA.Certificate)); err != nil {
		return Public{}, fmt.Errorf("the public secrets file's OS CA: %w", err)
	}
	return p, nil
}

// Generate creates the core material: the OS CA, the recovery secret, and empty lists of revoked
// and retired names at trust generation 1. AddCluster and Sync add the clusters.
func Generate(now time.Time) (Secrets, error) {
	ca, err := pki.NewOSCA(now)
	if err != nil {
		return Secrets{}, err
	}
	secret := make([]byte, RecoverySecretSize)
	if _, err := rand.Read(secret); err != nil {
		return Secrets{}, err
	}
	s := Secrets{Version: Version, OSCA: ca, RecoverySecret: secret}
	if err := s.startLists(); err != nil {
		return Secrets{}, err
	}
	return s, nil
}

// ClusterNames are the names of the clusters the file holds, in name order.
func (s Secrets) ClusterNames() []string {
	return slices.Sorted(maps.Keys(s.Clusters))
}

// String returns a redacted summary, so logging or an error wrapping a Secrets never leaks the
// recovery secret, a private key or a material.
func (s Secrets) String() string {
	subject := "invalid"
	if ca, _, err := s.OSCA.Parse(); err == nil {
		subject = ca.Subject.CommonName
	}
	rotation := ""
	if s.Rotation != nil {
		rotation = ", rotation: " + s.Rotation.String()
	}
	return fmt.Sprintf("clustersecrets.Secrets{version: %d, storeVersion: %d, trustGeneration: %d, osCA: %s, clusters: [%s]%s, redacted}",
		s.Version, s.StoreVersion, s.TrustGeneration, subject, strings.Join(s.ClusterNames(), " "), rotation)
}

// GoString redacts a Secrets the same way String does, so %#v in a log or test failure never
// prints a private key or the recovery secret either.
func (s Secrets) GoString() string {
	return s.String()
}

// Public returns the parts of the secrets that may be published.
func (s Secrets) Public() Public {
	p := Public{Version: s.Version, OSCA: pki.CertKey{Certificate: s.OSCA.Certificate}}
	for name, c := range s.Clusters {
		pc := PublicCluster{NodeCA: c.NodeCA.Current.Certificate}
		for m, material := range c.Materials {
			if material.Type == materials.X509CA {
				if pc.Materials == nil {
					pc.Materials = map[string]string{}
				}
				pc.Materials[m] = material.Current.Certificate
			}
		}
		if p.Clusters == nil {
			p.Clusters = map[string]PublicCluster{}
		}
		p.Clusters[name] = pc
	}
	return p
}

// Validate checks the secrets file, a running rotation included.
func (s Secrets) Validate() error {
	if s.Version != Version {
		return &VersionError{Got: s.Version}
	}
	if err := pki.ValidateCA(s.OSCA); err != nil {
		return fmt.Errorf("osCA: %w", err)
	}
	if err := s.validateClusters(); err != nil {
		return err
	}
	if len(s.RecoverySecret) != RecoverySecretSize {
		return fmt.Errorf("recoverySecret must be %d bytes", RecoverySecretSize)
	}
	if err := s.validateAccepted(); err != nil {
		return err
	}
	if err := s.validateLists(); err != nil {
		return err
	}
	if err := pki.RequireDistinctCAs(s.cas()...); err != nil {
		return err
	}
	if err := s.validateKubernetes(); err != nil {
		return err
	}
	return s.validateRotation()
}

// Encode returns the plaintext secrets file.
func (s Secrets) Encode() ([]byte, error) {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Clone is a copy of the secrets that shares nothing with them, so changing one leaves the other
// as it is.
func (s Secrets) Clone() (Secrets, error) {
	data, err := json.Marshal(s)
	if err != nil {
		return Secrets{}, err
	}
	var c Secrets
	if err := json.Unmarshal(data, &c); err != nil {
		return Secrets{}, err
	}
	return c, nil
}

// EncodeAs encodes the secrets in the format given: plaintext, or encrypted to the recipients,
// armored or not.
func (s Secrets) EncodeAs(format Format, recipients ...age.Recipient) ([]byte, error) {
	switch format {
	case FormatJSON:
		return s.Encode()
	case FormatAge:
		return s.Encrypt(recipients...)
	case FormatArmoredAge:
		encrypted, err := s.Encrypt(recipients...)
		if err != nil {
			return nil, err
		}
		var out bytes.Buffer
		w := armor.NewWriter(&out)
		if _, err := w.Write(encrypted); err != nil {
			return nil, err
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
		return append(out.Bytes(), '\n'), nil
	}
	return nil, fmt.Errorf("unknown format %d", format)
}

// Encrypt encodes the secrets and encrypts them to the recipients.
func (s Secrets) Encrypt(recipients ...age.Recipient) ([]byte, error) {
	if len(recipients) == 0 {
		return nil, errors.New("no recipients")
	}
	plain, err := s.Encode()
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	w, err := age.Encrypt(&out, recipients...)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(plain); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Format is how a secrets file is stored.
type Format int

const (
	FormatJSON Format = iota
	FormatAge
	FormatArmoredAge
)

// DetectFormat tells an age file, binary or armored, from plaintext JSON by its first bytes.
func DetectFormat(data []byte) (Format, error) {
	trimmed := bytes.TrimSpace(data)
	switch {
	case bytes.HasPrefix(data, []byte("age-encryption.org/")):
		return FormatAge, nil
	case bytes.HasPrefix(trimmed, []byte(armor.Header)):
		return FormatArmoredAge, nil
	case bytes.HasPrefix(trimmed, []byte("{")):
		return FormatJSON, nil
	}
	return 0, errors.New("the secrets file is neither age-encrypted nor JSON")
}

// Read decodes a secrets file in any format. identities is called only for age files,
// so reading plaintext never asks for a key.
func Read(data []byte, identities func() ([]age.Identity, error)) (Secrets, error) {
	format, err := DetectFormat(data)
	if err != nil {
		return Secrets{}, err
	}
	plain := data
	if format != FormatJSON {
		plain, err = DecryptAge(data, identities)
		if err != nil {
			return Secrets{}, err
		}
	}
	return ReadJSON(plain)
}

// DecryptAge reads the contents of a binary or armored age file.
func DecryptAge(data []byte, identities func() ([]age.Identity, error)) ([]byte, error) {
	format, err := DetectFormat(data)
	if err != nil || format == FormatJSON {
		return nil, errors.New("the file is not age-encrypted")
	}
	ids, err := identities()
	if err != nil {
		return nil, err
	}
	var r io.Reader = bytes.NewReader(data)
	if format == FormatArmoredAge {
		r = armor.NewReader(bytes.NewReader(bytes.TrimSpace(data)))
	}
	dec, err := age.Decrypt(r, ids...)
	if err != nil {
		return nil, fmt.Errorf("decrypt with age: %w", err)
	}
	return io.ReadAll(dec)
}

// ReadJSON decodes and validates the plaintext secrets file. It reads the version first, so a
// file of another version is refused for its version, not for fields this one lacks.
func ReadJSON(plain []byte) (Secrets, error) {
	var version struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(plain, &version); err != nil {
		return Secrets{}, fmt.Errorf("parse the secrets file: %w", err)
	}
	if version.Version != Version {
		return Secrets{}, fmt.Errorf("secrets file: %w", &VersionError{Got: version.Version})
	}
	// A rotation record of an earlier build of version 4 names its kind, which this one does not
	// read: that rotation is finished by the chalkctl that began it.
	var record struct {
		Rotation map[string]json.RawMessage `json:"rotation"`
	}
	if json.Unmarshal(plain, &record) == nil {
		if _, ok := record.Rotation["kind"]; ok {
			return Secrets{}, errors.New("the secrets file records a rotation in the format of an earlier chalkctl, which this one does not read; finish the rotation with the chalkctl that began it")
		}
	}
	var s Secrets
	decoder := json.NewDecoder(bytes.NewReader(plain))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&s); err != nil {
		return Secrets{}, fmt.Errorf("parse the secrets file: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Secrets{}, errors.New("the secrets file must hold a single JSON object")
	}
	if err := s.Validate(); err != nil {
		return Secrets{}, fmt.Errorf("secrets file: %w", err)
	}
	return s, nil
}
