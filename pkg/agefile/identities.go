package agefile

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"filippo.io/age"
	"filippo.io/age/plugin"
	"github.com/google/shlex"
)

// The environment variables SOPS reads its age identities from.
const (
	KeyEnv        = "SOPS_AGE_KEY"
	KeyCmdEnv     = "SOPS_AGE_KEY_CMD"
	KeyFileEnv    = "SOPS_AGE_KEY_FILE"
	SSHKeyFileEnv = "SOPS_AGE_SSH_PRIVATE_KEY_FILE"
	SSHKeyCmdEnv  = "SOPS_AGE_SSH_PRIVATE_KEY_CMD"
)

// Lookup finds age identities, in named files or where SOPS looks for them.
type Lookup struct {
	// UI talks to the user for age plugins.
	UI *plugin.ClientUI
	// Passphrase asks for the passphrase of the encrypted SSH key in file.
	Passphrase func(file string) SSHPassphrase
	// Warn is told of a default file that exists but cannot be used; the lookup goes on without it.
	Warn func(error)
	// Opened, when set, is called with each identity file before it is parsed.
	Opened func(file string)
}

// File parses an identity file: age identities, one per line, or an SSH private key. Its errors
// name the file, never its contents.
func (l Lookup) File(file string) ([]age.Identity, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if l.Opened != nil {
		l.Opened(file)
	}
	ids, err := ParseIdentities(data, l.UI, l.passphrase(file), func() ([]byte, error) { return os.ReadFile(file + ".pub") })
	if err != nil {
		return nil, fmt.Errorf("identity %s: %w", file, err)
	}
	return ids, nil
}

// Identities returns the identities of all the files, which must load, or, when files is
// empty, those of every place SOPS reads age identities from, as SOPS v3.13 does:
//
//   - SOPS_AGE_KEY: identities, separated by whitespace or newlines;
//   - SOPS_AGE_KEY_CMD: a command, split as a shell would but not run by one, whose output holds
//     identities;
//   - SOPS_AGE_KEY_FILE: an identity file;
//   - sops/age/keys.txt in the user config directory;
//   - SOPS_AGE_SSH_PRIVATE_KEY_FILE: an SSH private key;
//   - SOPS_AGE_SSH_PRIVATE_KEY_CMD: a command whose output is an unencrypted SSH private key;
//   - ~/.ssh/id_ed25519 and ~/.ssh/id_rsa.
//
// Every source found adds its identities. A file or command an environment variable names must
// work; a default file that does not exist is skipped, and one that cannot be used is reported to
// Warn and skipped. Unlike SOPS, the commands get no SOPS_AGE_RECIPIENT, as an age file does not
// name its recipients, and they write their standard error to the user's.
func (l Lookup) Identities(files []string) ([]age.Identity, error) {
	var ids []age.Identity
	if len(files) > 0 {
		for _, f := range files {
			parsed, err := l.File(f)
			if err != nil {
				return nil, err
			}
			ids = append(ids, parsed...)
		}
		return ids, nil
	}
	add := func(parsed []age.Identity, err error) error {
		if errors.Is(err, ErrNoIdentities) {
			return nil
		}
		ids = append(ids, parsed...)
		return err
	}
	if v := os.Getenv(KeyEnv); v != "" {
		if err := add(ParseIdentities(splitWords(v), l.UI, nil, nil)); err != nil {
			return nil, fmt.Errorf("%s: %w", KeyEnv, err)
		}
	}
	if v := os.Getenv(KeyCmdEnv); v != "" {
		out, err := run(v)
		if err == nil {
			err = add(ParseIdentities(out, l.UI, nil, nil))
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", KeyCmdEnv, err)
		}
	}
	if v := os.Getenv(KeyFileEnv); v != "" {
		if err := add(l.File(v)); err != nil {
			return nil, fmt.Errorf("%s: %w", KeyFileEnv, err)
		}
	}
	if dir, err := configDir(); err == nil {
		l.defaultFile(filepath.Join(dir, "sops", "age", "keys.txt"), add)
	}
	if v := os.Getenv(SSHKeyFileEnv); v != "" {
		if err := add(l.File(v)); err != nil {
			return nil, fmt.Errorf("%s: %w", SSHKeyFileEnv, err)
		}
	}
	if v := os.Getenv(SSHKeyCmdEnv); v != "" {
		out, err := run(v)
		if err == nil {
			err = add(ParseIdentities(out, nil, nil, nil))
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", SSHKeyCmdEnv, err)
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		l.defaultFile(filepath.Join(home, ".ssh", "id_ed25519"), add)
		l.defaultFile(filepath.Join(home, ".ssh", "id_rsa"), add)
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("no usable age identity was found; pass --identity, or set one up where SOPS finds it, such as with %s", KeyFileEnv)
	}
	return ids, nil
}

// defaultFile adds the identities of a default identity file, which may be missing.
func (l Lookup) defaultFile(file string, add func([]age.Identity, error) error) {
	if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
		return
	}
	// A default key may be one age cannot use, such as an encrypted SSH key in the old format
	// without its .pub; another one may still decrypt the file.
	if err := add(l.File(file)); err != nil && l.Warn != nil {
		l.Warn(err)
	}
}

func (l Lookup) passphrase(file string) SSHPassphrase {
	if l.Passphrase == nil {
		return nil
	}
	return l.Passphrase(file)
}

// configDir is the user config directory as SOPS finds it: os.UserConfigDir, except that
// XDG_CONFIG_HOME applies on macOS too.
func configDir() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" && runtime.GOOS == "darwin" {
		return dir, nil
	}
	return os.UserConfigDir()
}

// splitWords puts each whitespace-separated word of SOPS_AGE_KEY on its own line, skipping
// comment lines, as SOPS allows several identities on one line there.
func splitWords(s string) []byte {
	var out bytes.Buffer
	for line := range strings.Lines(s) {
		if strings.HasPrefix(line, "#") {
			continue
		}
		for _, w := range strings.Fields(line) {
			out.WriteString(w + "\n")
		}
	}
	return out.Bytes()
}

// run runs the command, split as SOPS splits it, and returns its output. Its standard error is
// the user's, for commands that ask for something.
func run(command string) ([]byte, error) {
	args, err := shlex.Split(command)
	if err != nil {
		return nil, fmt.Errorf("split the command: %w", err)
	}
	if len(args) == 0 {
		return nil, errors.New("the command is empty")
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("run %s: %w", args[0], err)
	}
	return out, nil
}
