// Package contexts reads and writes chalkctl's contexts: named entries of the user's config file,
// $XDG_CONFIG_HOME/chalkos/config.yaml, each naming the cluster files, the cluster and the client
// file or secrets file a command uses. The file holds names and paths, never key material; client
// files chalkctl writes for a context go to clients/<context>.json beside it.
//
// chalkctl and chalklab share this package, so both agree on the format and the file modes.
package contexts

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
)

const (
	// Version is the version of the config file this package reads and writes.
	Version = 1
	// Env names the environment variable that names the context of a shell.
	Env = "CHALKOSCONTEXT"
	// FileName is the config file's name in its directory.
	FileName = "config.yaml"
	// ClientsDir is the directory beside the config file that holds the client files chalkctl
	// writes for contexts.
	ClientsDir = "clients"
)

// Context selects a cluster of some cluster files and the credentials for it. Every field may be
// empty.
type Context struct {
	// File is the cluster files, a file or a folder, as an absolute path.
	File string `yaml:"file,omitempty" json:"file,omitempty"`
	// Cluster is the cluster of those files.
	Cluster string `yaml:"cluster,omitempty" json:"cluster,omitempty"`
	// Client is a client file; a relative path is relative to the config file's directory.
	Client string `yaml:"client,omitempty" json:"client,omitempty"`
	// Secrets is a secrets file or provider URI, as chalkctl's --secrets takes it, but never -.
	Secrets string `yaml:"secrets,omitempty" json:"secrets,omitempty"`
}

// Config is the config file: the contexts by name and the current one.
type Config struct {
	Version int `yaml:"version"`
	// Current is the context in effect when neither --context nor $CHALKOSCONTEXT names one.
	Current  string              `yaml:"current,omitempty"`
	Contexts map[string]*Context `yaml:"contexts,omitempty"`

	dir string
}

// namePattern is what a context's name looks like.
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`)

// ValidName refuses a name that is no context's.
func ValidName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("%q is no context name: use lowercase letters, digits, dots and dashes, starting with a letter or digit", name)
	}
	return nil
}

// Dir is the directory of the config file: $XDG_CONFIG_HOME/chalkos, else ~/.config/chalkos;
// empty when neither is known.
func Dir() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "chalkos")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "chalkos")
	}
	return ""
}

// Load reads the config file in dir. A missing file is an empty config, which Save creates.
func Load(dir string) (*Config, error) {
	c := &Config{Version: Version, dir: dir}
	if dir == "" {
		return c, nil
	}
	data, err := os.ReadFile(c.Path())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return c, nil
	case err != nil:
		return nil, err
	}
	if err := c.decode(data); err != nil {
		return nil, fmt.Errorf("%s: %w", c.Path(), err)
	}
	return c, nil
}

func (c *Config) decode(data []byte) error {
	var version struct {
		Version int `yaml:"version"`
	}
	if err := yaml.Load(data, &version); err != nil {
		return err
	}
	if version.Version != Version {
		return fmt.Errorf("version %d is not supported (want %d); write the file again with chalkctl context set", version.Version, Version)
	}
	if err := yaml.Load(data, c, yaml.WithKnownFields(), yaml.WithUniqueKeys(), yaml.WithSingleDocument()); err != nil {
		return err
	}
	for _, name := range c.Names() {
		if err := ValidName(name); err != nil {
			return err
		}
		if c.Contexts[name] == nil {
			c.Contexts[name] = &Context{}
		}
		if err := c.Contexts[name].check(); err != nil {
			return fmt.Errorf("context %s: %w", name, err)
		}
	}
	if c.Current != "" && c.Contexts[c.Current] == nil {
		return fmt.Errorf("current names the context %s, which the file does not hold", c.Current)
	}
	return nil
}

// check refuses a context chalkctl could not use.
func (x *Context) check() error {
	if x.Secrets == "-" {
		return errors.New("secrets can't be -: a later command can't read standard input in its place")
	}
	if x.File != "" && !filepath.IsAbs(x.File) {
		return fmt.Errorf("file %s is not an absolute path", x.File)
	}
	return nil
}

// Dir is the directory of the config file.
func (c *Config) Dir() string { return c.dir }

// Path is the config file's path.
func (c *Config) Path() string { return filepath.Join(c.dir, FileName) }

// Names are the contexts' names, sorted.
func (c *Config) Names() []string { return slices.Sorted(maps.Keys(c.Contexts)) }

// Get is the context of the name; a name the file does not hold is an error that says so.
func (c *Config) Get(name string) (*Context, error) {
	x := c.Contexts[name]
	if x == nil {
		return nil, fmt.Errorf("context %s does not exist; chalkctl context list shows the contexts", name)
	}
	return x, nil
}

// Set creates or replaces the context of the name. The first context of the file becomes the
// current one.
func (c *Config) Set(name string, x Context) error {
	if err := ValidName(name); err != nil {
		return err
	}
	if err := x.check(); err != nil {
		return fmt.Errorf("context %s: %w", name, err)
	}
	if c.Contexts == nil {
		c.Contexts = map[string]*Context{}
	}
	if len(c.Contexts) == 0 && c.Current == "" {
		c.Current = name
	}
	c.Contexts[name] = &x
	return nil
}

// Delete deletes the context of the name and the client file it owns, which it returns; empty
// when it owns none. Deleting the current context clears Current. The config file changes at Save.
func (c *Config) Delete(name string) (string, error) {
	x, err := c.Get(name)
	if err != nil {
		return "", err
	}
	delete(c.Contexts, name)
	if c.Current == name {
		c.Current = ""
	}
	if x.Client == "" || !c.Owned(x.Client) {
		return "", nil
	}
	path := c.ClientPath(x.Client)
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return path, nil
}

// ClientPath is the absolute path of a context's client file, which may be relative to the config
// file's directory.
func (c *Config) ClientPath(client string) string {
	if client == "" || filepath.IsAbs(client) {
		return client
	}
	return filepath.Join(c.dir, client)
}

// Owned reports whether the client file is one chalkctl wrote for a context, under clients/,
// which deleting the context deletes.
func (c *Config) Owned(client string) bool {
	rel, err := filepath.Rel(filepath.Join(c.dir, ClientsDir), c.ClientPath(client))
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !strings.Contains(rel, string(filepath.Separator))
}

// OwnedClient is where the client file chalkctl writes for the context of the name goes, relative
// to the config file's directory, as a context's Client holds it.
func OwnedClient(name string) string { return filepath.Join(ClientsDir, name+".json") }

// WriteClient replaces the client file chalkctl keeps for the context of the name with data, mode
// 0600 in directories it creates 0700, and returns its path relative to the config file's
// directory, for the context's Client.
func (c *Config) WriteClient(name string, data []byte) (string, error) {
	if err := ValidName(name); err != nil {
		return "", err
	}
	if c.dir == "" {
		return "", errors.New("there is no config directory: set $XDG_CONFIG_HOME or $HOME")
	}
	if err := os.MkdirAll(filepath.Join(c.dir, ClientsDir), 0o700); err != nil {
		return "", err
	}
	rel := OwnedClient(name)
	if err := atomicfile.WriteFile(c.ClientPath(rel), data, 0o600); err != nil {
		return "", err
	}
	return rel, nil
}

// Encode returns the config file.
func (c *Config) Encode() ([]byte, error) {
	c.Version = Version
	return yaml.Dump(c, yaml.WithLineWidth(-1))
}

// Save writes the config file in one step, mode 0600 in a directory it creates 0700.
func (c *Config) Save() error {
	if c.dir == "" {
		return errors.New("there is no config directory: set $XDG_CONFIG_HOME or $HOME")
	}
	data, err := c.Encode()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return err
	}
	return atomicfile.WriteFile(c.Path(), data, 0o600)
}
