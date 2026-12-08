// Package clustersecrets holds one cluster's secrets file: its cluster CA and node issuer, its
// recovery secret, its signed lists and trust generation, the age recipients, the materials its
// images declare, the rotation of what it holds, and how a command locks the file and replaces it,
// keeping its previous version.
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

	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// Version is the only version of the secrets file this package reads and writes.
const Version = 5

// VersionError is a secrets file of another version than this package reads.
type VersionError struct{ Got int }

func (e *VersionError) Error() string {
	return fmt.Sprintf("version %d is not supported; chalkos reads version %d only, so generate new secrets with chalkctl gen secrets --cluster <name>", e.Got, Version)
}

// Secrets are one cluster's secrets.
type Secrets struct {
	Version int `json:"version"`
	// Cluster names the cluster the file is of; a file read for another cluster is refused.
	Cluster string `json:"cluster"`
	// Flavor is the cluster's flavor, as its Cluster names it; empty for plain images.
	Flavor string `json:"flavor,omitempty"`
	// StoreVersion moves on with every write of the file, so a node's materials say which version
	// they were cut from.
	StoreVersion uint64 `json:"storeVersion"`
	// Recipients are the age recipients an encrypted secrets file is encrypted to. They are kept
	// inside it, where nobody without its key can change them, so a command that changes the
	// file encrypts it to them again.
	Recipients []string `json:"recipients,omitempty"`
	// CA is the cluster CA: it issues client certificates and the node issuer, signs the lists,
	// and never leaves the file with its key. While it rotates, Next holds the new one until the
	// switch and Accepted the old one after it.
	CA Material `json:"ca"`
	// NodeIssuer issues the certificates of the cluster's nodes; the nodes that renew them hold
	// it.
	NodeIssuer Material `json:"nodeIssuer"`
	// RecoverySecret is what each node's recovery key is derived from.
	RecoverySecret []byte `json:"recoverySecret"`
	// TrustGeneration moves on with every change of what the cluster's nodes trust or refuse: each
	// phase of a CA or node issuer rotation and a list update. Nodes report the generation they
	// hold, so chalkctl refuses a copy of the file older than theirs.
	TrustGeneration uint64 `json:"trustGeneration"`
	// Revocations are the cutoffs before which certificates of a name are refused, Retired the
	// names never issued again; both signed with the cluster CA.
	Revocations SignedList `json:"revocations"`
	Retired     SignedList `json:"retired"`
	// LongestClientLifetime is the longest validity of a client certificate issued from the file:
	// a cutoff is pruned only once every certificate it refuses has expired.
	LongestClientLifetime Lifetime `json:"longestClientLifetime,omitzero"`
	// Materials are the managed materials the cluster's images declare, by name.
	Materials map[string]*Material `json:"materials,omitempty"`
	// Rotation records the rotation that runs, if one does.
	Rotation *Rotation `json:"rotation,omitempty"`
	// PendingRevocations are the revocations whose flavor part failed, in name order. The
	// cluster's next command runs them again first.
	PendingRevocations []PendingRevocation `json:"pendingRevocations,omitempty"`
	// Initialized records the cluster's bootstrap, by its flavor's descriptor; nil before it.
	Initialized *Initialized `json:"initialized,omitempty"`
}

// Public is the public half, <cluster>.pub.json: the cluster CA's certificates, current first,
// then those accepted, and the node issuer's alike. It feeds anchors and client files.
type Public struct {
	Version    int      `json:"version"`
	Cluster    string   `json:"cluster"`
	CA         []string `json:"ca"`
	NodeIssuer []string `json:"nodeIssuer"`
}

// ReadPublic decodes <cluster>.pub.json.
func ReadPublic(data []byte) (Public, error) {
	var p Public
	if err := json.Unmarshal(data, &p); err != nil {
		return Public{}, fmt.Errorf("parse the public secrets file: %w", err)
	}
	if p.Version != Version {
		return Public{}, fmt.Errorf("the public secrets file is version %d; chalkos reads version %d only", p.Version, Version)
	}
	if p.Cluster == "" {
		return Public{}, errors.New("the public secrets file names no cluster")
	}
	if len(p.CA) == 0 {
		return Public{}, errors.New("the public secrets file holds no cluster CA")
	}
	if _, err := pki.ParseCertificate([]byte(p.CA[0])); err != nil {
		return Public{}, fmt.Errorf("the public secrets file's cluster CA: %w", err)
	}
	return p, nil
}

// Generate makes a cluster's secrets: a cluster CA, its node issuer, a recovery secret and empty
// signed lists at trust generation 1. Sync adds the materials.
func Generate(cluster, flavor string, now time.Time) (Secrets, error) {
	ca, err := pki.NewClusterCA(cluster, now)
	if err != nil {
		return Secrets{}, err
	}
	issuer, err := pki.NewNodeIssuer(ca, cluster, now)
	if err != nil {
		return Secrets{}, err
	}
	secret := make([]byte, RecoverySecretSize)
	if _, err := rand.Read(secret); err != nil {
		return Secrets{}, err
	}
	s := Secrets{
		Version: Version, Cluster: cluster, Flavor: flavor, RecoverySecret: secret,
		CA: caMaterial(ca), NodeIssuer: caMaterial(issuer),
	}
	if err := s.startLists(); err != nil {
		return Secrets{}, err
	}
	return s, nil
}

func caMaterial(ca pki.CertKey) Material {
	return Material{Type: materials.X509CA, Current: Value{Certificate: ca.Certificate, Key: ca.Key}}
}

// String returns a redacted summary, so logging or an error wrapping a Secrets never leaks the
// recovery secret, a private key or a material.
func (s Secrets) String() string {
	subject := "invalid"
	if ca, _, err := s.CA.Current.CertKey().Parse(); err == nil {
		subject = ca.Subject.CommonName
	}
	rotation := ""
	if s.Rotation != nil {
		rotation = ", rotation: " + s.Rotation.String()
	}
	return fmt.Sprintf("clustersecrets.Secrets{version: %d, cluster: %s, storeVersion: %d, trustGeneration: %d, ca: %s, materials: [%s]%s, redacted}",
		s.Version, s.Cluster, s.StoreVersion, s.TrustGeneration, subject, strings.Join(slices.Sorted(maps.Keys(s.Materials)), " "), rotation)
}

// GoString redacts a Secrets the same way String does, so %#v in a log or test failure never
// prints a private key or the recovery secret either.
func (s Secrets) GoString() string {
	return s.String()
}

// Public returns the parts of the secrets that may be published.
func (s Secrets) Public() Public {
	certs := func(m Material) []string {
		out := []string{m.Current.Certificate}
		for _, a := range m.Accepted {
			out = append(out, a.Certificate)
		}
		return out
	}
	return Public{Version: s.Version, Cluster: s.Cluster, CA: certs(s.CA), NodeIssuer: certs(s.NodeIssuer)}
}

// Validate checks the secrets file, a running rotation included.
func (s Secrets) Validate() error {
	if s.Version != Version {
		return &VersionError{Got: s.Version}
	}
	if s.Cluster == "" {
		return errors.New("cluster: the secrets file names no cluster")
	}
	if err := s.validateCA(); err != nil {
		return err
	}
	if err := s.validateNodeIssuer(); err != nil {
		return err
	}
	for _, m := range slices.Sorted(maps.Keys(s.Materials)) {
		if err := validateMaterial(s.Materials[m]); err != nil {
			return fmt.Errorf("materials.%s: %w", m, err)
		}
	}
	if len(s.RecoverySecret) != RecoverySecretSize {
		return fmt.Errorf("recoverySecret must be %d bytes", RecoverySecretSize)
	}
	if err := s.validateLists(); err != nil {
		return err
	}
	if err := pki.RequireDistinctCAs(s.cas()...); err != nil {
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
	plain, err := s.Encode()
	if err != nil {
		return nil, err
	}
	return EncryptAge(plain, recipients...)
}

// EncryptAge encrypts plain to the recipients as a binary age file, which DecryptAge reads.
func EncryptAge(plain []byte, recipients ...age.Recipient) ([]byte, error) {
	if len(recipients) == 0 {
		return nil, errors.New("no recipients")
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
