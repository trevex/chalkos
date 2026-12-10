package agefile

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"filippo.io/age"
	"filippo.io/age/agessh"
	"golang.org/x/crypto/ssh"
)

// lookupEnv gives the test an empty home and config directory and unsets SOPS's variables. It
// returns the home directory.
func lookupEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	for _, env := range []string{KeyEnv, KeyCmdEnv, KeyFileEnv, SSHKeyFileEnv, SSHKeyCmdEnv} {
		t.Setenv(env, "")
	}
	return home
}

func write(t *testing.T, path, data string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func newKey(t *testing.T) *age.X25519Identity {
	t.Helper()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// sshKey writes an unencrypted ed25519 SSH key to path and returns its recipient.
func sshKey(t *testing.T, path string) age.Recipient {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, string(pem.EncodeToMemory(block)))
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	r, err := agessh.NewEd25519Recipient(sshPub)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// recipients returns the recipients of the X25519 identities among ids, and counts the others.
func recipients(ids []age.Identity) (x25519 []string, other int) {
	for _, id := range ids {
		if x, ok := id.(*age.X25519Identity); ok {
			x25519 = append(x25519, x.Recipient().String())
		} else {
			other++
		}
	}
	slices.Sort(x25519)
	return x25519, other
}

// decrypts reports whether ids decrypt a file encrypted to r.
func decrypts(t *testing.T, ids []age.Identity, r age.Recipient) bool {
	t.Helper()
	data, err := Encrypt([]byte("x"), r)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Decrypt(data, func() ([]age.Identity, error) { return ids, nil })
	return err == nil
}

func TestIdentitiesFromEachSource(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, home string, key *age.X25519Identity)
	}{
		{"SOPS_AGE_KEY", func(t *testing.T, _ string, key *age.X25519Identity) {
			t.Setenv(KeyEnv, "# comment\n"+key.String()+"\n")
		}},
		{"SOPS_AGE_KEY_CMD", func(t *testing.T, home string, key *age.X25519Identity) {
			// The command is split as a shell would split it: the quoted path holds a space.
			file := write(t, filepath.Join(home, "with space", "key"), key.String()+"\n")
			t.Setenv(KeyCmdEnv, `cat "`+file+`"`)
		}},
		{"SOPS_AGE_KEY_FILE", func(t *testing.T, home string, key *age.X25519Identity) {
			t.Setenv(KeyFileEnv, write(t, filepath.Join(home, "elsewhere.txt"), key.String()+"\n"))
		}},
		{"keys.txt in XDG_CONFIG_HOME", func(t *testing.T, home string, key *age.X25519Identity) {
			write(t, filepath.Join(home, "xdg", "sops", "age", "keys.txt"), key.String()+"\n")
		}},
		{"keys.txt in the default config directory", func(t *testing.T, _ string, key *age.X25519Identity) {
			t.Setenv("XDG_CONFIG_HOME", "")
			dir, err := os.UserConfigDir()
			if err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dir, "sops", "age", "keys.txt"), key.String()+"\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := lookupEnv(t)
			key := newKey(t)
			tc.setup(t, home, key)
			ids, err := Lookup{}.Identities(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if got, other := recipients(ids); !slices.Equal(got, []string{key.Recipient().String()}) || other != 0 {
				t.Errorf("identities = %v and %d others, want %s", got, other, key.Recipient())
			}
		})
	}
}

func TestIdentitiesFromSSHKeys(t *testing.T) {
	home := lookupEnv(t)
	ed := sshKey(t, filepath.Join(home, ".ssh", "id_ed25519"))
	named := sshKey(t, filepath.Join(home, "keys", "deploy"))
	t.Setenv(SSHKeyFileEnv, filepath.Join(home, "keys", "deploy"))
	fromCmd := sshKey(t, filepath.Join(home, "keys", "cmd"))
	t.Setenv(SSHKeyCmdEnv, "cat "+filepath.Join(home, "keys", "cmd"))
	ids, err := Lookup{}.Identities(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 3 {
		t.Fatalf("got %d identities, want 3", len(ids))
	}
	for name, r := range map[string]age.Recipient{"id_ed25519": ed, SSHKeyFileEnv: named, SSHKeyCmdEnv: fromCmd} {
		if !decrypts(t, ids, r) {
			t.Errorf("the key of %s is missing", name)
		}
	}
}

// As SOPS does, every source adds its identities: none hides another.
func TestIdentitiesCombineSources(t *testing.T) {
	home := lookupEnv(t)
	var want []string
	add := func() *age.X25519Identity {
		k := newKey(t)
		want = append(want, k.Recipient().String())
		return k
	}
	k1, k2 := add(), add()
	t.Setenv(KeyEnv, k1.String()+" "+k2.String()) // several on one line
	t.Setenv(KeyCmdEnv, "echo "+add().String())
	t.Setenv(KeyFileEnv, write(t, filepath.Join(home, "file.txt"), add().String()+"\n"))
	write(t, filepath.Join(home, "xdg", "sops", "age", "keys.txt"), add().String()+"\n")
	ssh := sshKey(t, filepath.Join(home, ".ssh", "id_ed25519"))
	ids, err := Lookup{}.Identities(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	if got, other := recipients(ids); !slices.Equal(got, want) || other != 1 {
		t.Errorf("identities = %v and %d others, want %v and the SSH key", got, other, want)
	}
	if !decrypts(t, ids, ssh) {
		t.Error("the SSH key is missing")
	}
}

// A named --identity is the only source: SOPS's places are not read.
func TestIdentitiesNamedFilesWin(t *testing.T) {
	home := lookupEnv(t)
	t.Setenv(KeyEnv, newKey(t).String())
	write(t, filepath.Join(home, "xdg", "sops", "age", "keys.txt"), newKey(t).String()+"\n")
	key := newKey(t)
	file := write(t, filepath.Join(home, "named"), key.String()+"\n")
	ids, err := Lookup{}.Identities(t.Context(), []string{file})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := recipients(ids); !slices.Equal(got, []string{key.Recipient().String()}) || len(ids) != 1 {
		t.Errorf("identities = %v, want only the named one", got)
	}
	if _, err := (Lookup{}).Identities(t.Context(), []string{filepath.Join(home, "missing")}); err == nil {
		t.Error("a missing named file is not an error")
	}
}

func TestIdentitiesNothingFound(t *testing.T) {
	lookupEnv(t)
	if _, err := (Lookup{}).Identities(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "--identity") {
		t.Errorf("err = %v, want one that says to pass --identity", err)
	}
}

// As in SOPS, a source that fails or holds no identity is a warning and is skipped: another
// source may still decrypt the file. A default file that is missing is skipped silently.
func TestIdentitiesSourceErrorsAreWarnings(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, home string) (want string)
	}{
		{"missing SOPS_AGE_KEY_FILE", func(t *testing.T, home string) string {
			t.Setenv(KeyFileEnv, filepath.Join(home, "missing"))
			return KeyFileEnv
		}},
		{"empty SOPS_AGE_KEY_FILE", func(t *testing.T, home string) string {
			t.Setenv(KeyFileEnv, write(t, filepath.Join(home, "empty"), "# only a comment\n"))
			return KeyFileEnv
		}},
		{"missing SOPS_AGE_SSH_PRIVATE_KEY_FILE", func(t *testing.T, home string) string {
			t.Setenv(SSHKeyFileEnv, filepath.Join(home, "missing"))
			return SSHKeyFileEnv
		}},
		{"failing SOPS_AGE_KEY_CMD", func(t *testing.T, _ string) string {
			t.Setenv(KeyCmdEnv, "false")
			return KeyCmdEnv
		}},
		{"failing SOPS_AGE_SSH_PRIVATE_KEY_CMD", func(t *testing.T, _ string) string {
			t.Setenv(SSHKeyCmdEnv, "false")
			return SSHKeyCmdEnv
		}},
		{"unusable default file", func(t *testing.T, home string) string {
			return write(t, filepath.Join(home, "xdg", "sops", "age", "keys.txt"), "garbage\n")
		}},
		{"empty default file", func(t *testing.T, home string) string {
			return write(t, filepath.Join(home, "xdg", "sops", "age", "keys.txt"), "")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := lookupEnv(t)
			want := tc.setup(t, home)
			key := sshKey(t, filepath.Join(home, ".ssh", "id_ed25519"))
			var warned []error
			l := Lookup{Warn: func(err error) { warned = append(warned, err) }}
			ids, err := l.Identities(t.Context(), nil)
			if err != nil || !decrypts(t, ids, key) {
				t.Fatalf("identities = %v, %v, want ~/.ssh/id_ed25519", ids, err)
			}
			if len(warned) != 1 || !strings.Contains(warned[0].Error(), want) {
				t.Errorf("warnings = %v, want one naming %s", warned, want)
			}

			// Without another identity, the lookup fails and lists the source's error.
			os.Remove(filepath.Join(home, ".ssh", "id_ed25519"))
			_, err = l.Identities(t.Context(), nil)
			if err == nil || !strings.Contains(err.Error(), "--identity") || !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want one that says to pass --identity and names %s", err, want)
			}
		})
	}
	t.Run("bad SOPS_AGE_KEY is not echoed", func(t *testing.T) {
		lookupEnv(t)
		t.Setenv(KeyEnv, "not-a-key")
		_, err := Lookup{}.Identities(t.Context(), nil)
		if err == nil || !strings.Contains(err.Error(), KeyEnv) || strings.Contains(err.Error(), "not-a-key") {
			t.Errorf("err = %v, want a bad %s that is not echoed", err, KeyEnv)
		}
	})
}

// Cancelling the context stops an identity command that does not finish.
func TestIdentitiesCommandCancelled(t *testing.T) {
	lookupEnv(t)
	t.Setenv(KeyCmdEnv, "sleep 600")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Lookup{}.Identities(ctx, nil)
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want the cancelled command", err)
	}
}
