// Package agefile reads and writes files encrypted with age, as the age CLI does: it parses
// recipients and identity files, encrypts to recipients, and decrypts binary and armored files.
package agefile

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"filippo.io/age"
	"filippo.io/age/agessh"
	"filippo.io/age/armor"
	"filippo.io/age/plugin"
	"filippo.io/age/tag"
	"golang.org/x/crypto/ssh"
)

// ParseRecipient parses an age recipient as the age CLI does: native X25519 and post-quantum
// keys, tag recipients, SSH public keys, and recipients of age plugins, which run the plugin
// binary from PATH and talk to the user through ui.
func ParseRecipient(s string, ui *plugin.ClientUI) (age.Recipient, error) {
	switch {
	case strings.HasPrefix(s, "age1tag1") || strings.HasPrefix(s, "age1tagpq1"):
		return tag.ParseRecipient(s)
	case strings.HasPrefix(s, "age1pq1"):
		return age.ParseHybridRecipient(s)
	// Plugin recipients are age1<plugin name>1<data>.
	case strings.HasPrefix(s, "age1") && strings.Count(s, "1") > 1:
		if ui == nil {
			return nil, errors.New("a plugin recipient requires a UI")
		}
		return plugin.NewRecipient(s, ui)
	case strings.HasPrefix(s, "age1"):
		return age.ParseX25519Recipient(s)
	case strings.HasPrefix(s, "ssh-"):
		return agessh.ParseRecipient(s)
	case strings.HasPrefix(strings.ToUpper(s), "AGE-SECRET-KEY-"):
		// Do not echo s: it is a secret key, not the recipient the caller meant to give.
		return nil, errors.New("a secret key was given where a recipient is expected")
	}
	// Do not echo s: an unrecognised recipient-shaped string may itself be a secret.
	return nil, errors.New("the recipient type is not recognised: want an age public key, an SSH public key, or an age plugin recipient")
}

// DefaultIdentityFiles are the identity files tried, in order, when none is named: age.key in
// chalkos's config directory configDir, then the SSH keys in home's .ssh. An empty configDir or
// home leaves its files out.
func DefaultIdentityFiles(configDir, home string) []string {
	var files []string
	if configDir != "" {
		files = append(files, filepath.Join(configDir, "age.key"))
	}
	if home != "" {
		files = append(files, filepath.Join(home, ".ssh", "id_ed25519"), filepath.Join(home, ".ssh", "id_rsa"))
	}
	return files
}

// SSHPassphrase supplies the passphrase of an encrypted SSH private key when it is first needed.
type SSHPassphrase func() ([]byte, error)

// ParseIdentities parses an identity file: one or more native or plugin identities, one per line,
// or an SSH private key in PEM form. publicKey is the matching SSH public key (the .pub file),
// needed only for encrypted SSH keys in the old PEM format.
func ParseIdentities(data []byte, ui *plugin.ClientUI, passphrase SSHPassphrase, publicKey func() ([]byte, error)) ([]age.Identity, error) {
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("-----BEGIN")) {
		return parseSSHIdentity(data, passphrase, publicKey)
	}
	var ids []age.Identity
	sc := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var id age.Identity
		var err error
		switch {
		case strings.HasPrefix(line, "AGE-PLUGIN-"):
			if ui == nil {
				err = errors.New("a plugin identity requires a UI")
				break
			}
			id, err = plugin.NewIdentity(line, ui)
		case strings.HasPrefix(line, "AGE-SECRET-KEY-PQ-1"):
			id, err = age.ParseHybridIdentity(line)
		case strings.HasPrefix(line, "AGE-SECRET-KEY-1"):
			id, err = age.ParseX25519Identity(line)
		default:
			// The line is not echoed: it may be a secret in the wrong file.
			err = errors.New("not an age identity")
		}
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		ids = append(ids, id)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, errors.New("no identities found")
	}
	return ids, nil
}

func parseSSHIdentity(pemBytes []byte, passphrase SSHPassphrase, publicKey func() ([]byte, error)) ([]age.Identity, error) {
	id, err := agessh.ParseIdentity(pemBytes)
	if missing, ok := errors.AsType[*ssh.PassphraseMissingError](err); ok {
		if passphrase == nil {
			return nil, errors.New("the SSH key is encrypted and a passphrase callback is required")
		}
		pub := missing.PublicKey
		if pub == nil {
			if publicKey == nil {
				return nil, errors.New("the SSH key has no embedded public key and no public key callback was given")
			}
			data, err := publicKey()
			if err != nil {
				return nil, fmt.Errorf("the SSH key is encrypted and its public key is needed: %w", err)
			}
			if pub, _, _, _, err = ssh.ParseAuthorizedKey(data); err != nil {
				return nil, fmt.Errorf("parse the SSH public key: %w", err)
			}
		}
		id, err := agessh.NewEncryptedSSHIdentity(pub, pemBytes, passphrase)
		if err != nil {
			return nil, err
		}
		return []age.Identity{id}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("parse the SSH private key: %w", err)
	}
	return []age.Identity{id}, nil
}

// Encrypted reports whether data is an age file, binary or armored, by its first bytes.
func Encrypted(data []byte) bool {
	return bytes.HasPrefix(data, []byte("age-encryption.org/")) || armored(data)
}

func armored(data []byte) bool {
	return bytes.HasPrefix(bytes.TrimSpace(data), []byte(armor.Header))
}

// Encrypt encrypts plain to the recipients as a binary age file.
func Encrypt(plain []byte, recipients ...age.Recipient) ([]byte, error) {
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

// Decrypt reads the contents of a binary or armored age file. identities is called once data is
// known to be one.
func Decrypt(data []byte, identities func() ([]age.Identity, error)) ([]byte, error) {
	if !Encrypted(data) {
		return nil, errors.New("the file is not age-encrypted")
	}
	ids, err := identities()
	if err != nil {
		return nil, err
	}
	var r io.Reader = bytes.NewReader(data)
	if armored(data) {
		r = armor.NewReader(bytes.NewReader(bytes.TrimSpace(data)))
	}
	dec, err := age.Decrypt(r, ids...)
	if err != nil {
		return nil, fmt.Errorf("decrypt with age: %w", err)
	}
	return io.ReadAll(dec)
}
