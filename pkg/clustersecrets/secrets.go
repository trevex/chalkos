// Package clustersecrets holds the cluster's secrets file: the CAs and keys of chalkos and of
// Kubernetes, the recovery secret, the file's age encryption, the rotation of what it holds, and
// how a command locks the file and replaces it, keeping its previous version.
package clustersecrets

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"

	"github.com/trevex/chalkos/pkg/pki"
)

// Version is the only version of the secrets file this package reads and writes.
const Version = 3

// Secrets is the cluster's secrets file. chalkctl gen secrets writes it; chalkctl rotate changes
// it.
type Secrets struct {
	Version int `json:"version"`
	// OSCA is the root every node and client of chalkd trusts. It issues client certificates and
	// the node CA, and never leaves the secrets file with its key.
	OSCA pki.CertKey `json:"osCA"`
	// NodeCA issues node certificates; control-plane nodes hold it to renew them.
	NodeCA pki.CertKey `json:"nodeCA"`
	// RecoverySecret is what each node's recovery key is derived from.
	RecoverySecret []byte `json:"recoverySecret"`
	// Kubernetes holds the secrets of the Kubernetes control plane.
	Kubernetes KubernetesSecrets `json:"kubernetes"`
	// Accepted holds the OS CAs still trusted besides OSCA while it rotates.
	Accepted Accepted `json:"accepted,omitzero"`
	// Rotation records the rotation that runs, if one does.
	Rotation *Rotation `json:"rotation,omitempty"`
	// Unrefreshed are the revocations a command run with --ignore-revoked did not refresh, in
	// flavor and node order. They outlast a rotation, as commands outside one refresh too.
	Unrefreshed []Unrefreshed `json:"unrefreshedRevocations,omitempty"`
	// Recipients are the age recipients an encrypted secrets file is encrypted to. They are kept
	// inside it, where nobody without its key can change them, so a command that changes the
	// file encrypts it to them again.
	Recipients []string `json:"recipients,omitempty"`
}

// Public is the public half of the secrets file, secrets.pub.json, which the osCA of mkImage and
// mkImages names to bake the OS CA into images.
type Public struct {
	Version    int              `json:"version"`
	OSCA       pki.CertKey      `json:"osCA"`
	NodeCA     pki.CertKey      `json:"nodeCA"`
	Kubernetes KubernetesPublic `json:"kubernetes"`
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

// Generate creates the OS CA, the node CA, the recovery secret and the Kubernetes
// secrets.
func Generate(now time.Time) (Secrets, error) {
	ca, err := pki.NewOSCA(now)
	if err != nil {
		return Secrets{}, err
	}
	nodeCA, err := pki.NewNodeCA(ca, now)
	if err != nil {
		return Secrets{}, err
	}
	secret := make([]byte, RecoverySecretSize)
	if _, err := rand.Read(secret); err != nil {
		return Secrets{}, err
	}
	k, err := NewKubernetesSecrets(now)
	if err != nil {
		return Secrets{}, err
	}
	return Secrets{Version: Version, OSCA: ca, NodeCA: nodeCA, RecoverySecret: secret, Kubernetes: *k}, nil
}

// String returns a redacted summary, so logging or an error wrapping a Secrets never leaks the
// recovery secret, a private key or the encryption key.
func (s Secrets) String() string {
	subject := "invalid"
	if ca, _, err := s.OSCA.Parse(); err == nil {
		subject = ca.Subject.CommonName
	}
	rotation := ""
	if s.Rotation != nil {
		rotation = ", rotation: " + s.Rotation.String()
	}
	return fmt.Sprintf("clustersecrets.Secrets{version: %d, osCA: %s%s, redacted}", s.Version, subject, rotation)
}

// GoString redacts a Secrets the same way String does, so %#v in a log or test failure never
// prints a private key or the recovery secret either.
func (s Secrets) GoString() string {
	return s.String()
}

// Public returns the parts of the secrets that may be published.
func (s Secrets) Public() Public {
	return Public{
		Version:    s.Version,
		OSCA:       pki.CertKey{Certificate: s.OSCA.Certificate},
		NodeCA:     pki.CertKey{Certificate: s.NodeCA.Certificate},
		Kubernetes: *s.Kubernetes.Public(),
	}
}

// Validate checks the secrets file, a running rotation included.
func (s Secrets) Validate() error {
	if s.Version != Version {
		return fmt.Errorf("version %d is not supported; chalkos reads version %d only, so generate new secrets with chalkctl gen secrets", s.Version, Version)
	}
	if err := pki.ValidateCA(s.OSCA); err != nil {
		return fmt.Errorf("osCA: %w", err)
	}
	if err := pki.ValidateNodeCA(s.NodeCA, s.OSCA.Certificate); err != nil {
		return fmt.Errorf("nodeCA: %w", err)
	}
	if len(s.RecoverySecret) != RecoverySecretSize {
		return fmt.Errorf("recoverySecret must be %d bytes", RecoverySecretSize)
	}
	if err := s.Kubernetes.Validate(); err != nil {
		return err
	}
	if err := s.validateAccepted(); err != nil {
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

// ReadJSON decodes and validates the plaintext cluster secrets bundle.
func ReadJSON(plain []byte) (Secrets, error) {
	var s Secrets
	decoder := json.NewDecoder(bytes.NewReader(plain))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&s); err != nil {
		return Secrets{}, fmt.Errorf("parse the secrets file: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Secrets{}, errors.New("the secrets file must hold a single cluster bundle")
	}
	if err := s.Validate(); err != nil {
		return Secrets{}, fmt.Errorf("secrets file: %w", err)
	}
	return s, nil
}
