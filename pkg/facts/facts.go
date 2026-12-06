// Package facts loads the node state change rules read as facts.<name>: the JSON content of a
// file, or the JSON a program of the image's store prints, run in a sandbox. The image declares
// its facts in /etc/chalkos/facts.json.
package facts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/command"
	"github.com/chalkos-dev/chalkos/pkg/hook/runner"
	"github.com/chalkos-dev/chalkos/pkg/jsonfile"
)

const (
	// FallbackSecret is the input that gives a command the fallback secret delivered with the
	// config, the only input there is.
	FallbackSecret = "fallbackSecret"
	// Timeout bounds a command: a delivery waits for its facts under the config lock.
	Timeout = 30 * time.Second
)

// Definition is a fact as facts.json declares it: a file, with the fields of it the fact keeps, or
// a command with the inputs it takes.
type Definition struct {
	File string `json:"file,omitempty"`
	// Fields are the keys of the file's object the fact keeps, so a rule and its messages see
	// nothing else of the file, such as the private keys beside a share's kind; none keeps it all.
	Fields []string `json:"fields,omitempty"`
	// HashOthers keeps the object's other keys too, each as the SHA-256 of its value, so a rule
	// can tell that the keys of a share changed without seeing them.
	HashOthers bool     `json:"hashOthers,omitempty"`
	Command    []string `json:"command,omitempty"`
	Inputs     []string `json:"inputs,omitempty"`
}

// Read reads the facts an image declares, refusing a fact chalkd could not load; a missing file
// declares none.
func Read(path string) (map[string]Definition, error) {
	return jsonfile.ReadDefs(path, "fact", check)
}

// Parse is Read of data, the content of the facts.json at path, as an image that does not run
// holds it.
func Parse(path string, data []byte) (map[string]Definition, error) {
	return jsonfile.ParseDefs(path, data, "fact", check)
}

func check(_ string, d Definition) error { return d.Check() }

// Check refuses a fact that is neither a file nor a program of the image's store with arguments,
// that takes inputs a file does not, or keeps or hashes fields a command does not.
func (d Definition) Check() error {
	switch {
	case (d.File == "") == (len(d.Command) == 0):
		return errors.New("it has either a file or a command")
	case len(d.Command) > 0 && (len(d.Fields) > 0 || d.HashOthers):
		return errors.New("only a file keeps fields or hashes them")
	case d.File != "" && len(d.Inputs) > 0:
		return errors.New("only a command takes inputs")
	case len(d.Command) > 0 && !command.InStore(d.Command[0]):
		return fmt.Errorf("the command %q is no program of the image's store", strings.Join(d.Command, " "))
	}
	for _, in := range d.Inputs {
		if in != FallbackSecret {
			return fmt.Errorf("there is no input %q; the inputs are %s", in, FallbackSecret)
		}
	}
	return nil
}

// Runner runs a command fact's program with stdin and returns what it prints, at most limit
// bytes; more is an error. It writes what the program writes to standard error to stderr as it
// comes, and stops the program when ctx ends.
type Runner interface {
	Run(ctx context.Context, c Command, stdin []byte, limit int, stderr io.Writer) ([]byte, error)
}

// Command is a command fact to run: the fact's name, its program with its arguments, and whether
// it reads the fallback secret, which a sandbox gives what testing the secret takes.
type Command struct {
	Name   string
	Argv   []string
	Secret bool
}

// Loader loads the facts of one delivery, each once, when a rule first reads it; the loaders For
// other inputs share what it loaded: a file is read once a delivery, and a command runs once for
// each input it reads. It is not for concurrent use: chalkd calls them in sequence, under the
// config lock.
type Loader struct {
	Definitions map[string]Definition
	Run         Runner
	// Input is what every command reads on standard input, config and oldConfig as rules see
	// them; Inputs holds the inputs a command receives besides when it declares them.
	Input  map[string]any
	Inputs map[string]any
	// Install reads every fact as null, files and commands alike, as at an install in place: the
	// node has no state yet for its facts to read, and what an earlier attempt that failed left
	// behind, such as a storage.json, is not the node's.
	Install bool
	// Timeout bounds each command; zero is Timeout.
	Timeout time.Duration
	// Journal emits the lines a command writes to standard error with the fact's fields; nil sends
	// them to the journal as chalkos-fact. Tests replace it.
	Journal func(fields map[string]string) func(runner.Line)

	ctx context.Context
	// loaded holds the facts by name as this loader's rules read them, overrides among them;
	// shared the files and the commands' results of the delivery, by fact and input.
	loaded map[string]loaded
	shared map[string]loaded
}

type loaded struct {
	value any
	err   error
}

// NewLoader is a loader for one delivery whose commands run under ctx.
func NewLoader(ctx context.Context, defs map[string]Definition, run Runner) *Loader {
	return &Loader{Definitions: defs, Run: run, ctx: ctx, loaded: map[string]loaded{}, shared: map[string]loaded{}}
}

// For is a loader of the same delivery whose commands read input instead, as for a check of
// another config set than the delivered one. It shares the facts l loaded, but not its overrides.
func (l *Loader) For(input map[string]any) *Loader {
	other := *l
	other.Input, other.loaded = input, map[string]loaded{}
	return &other
}

// Override makes name read as v for this loader, whatever the image declares, as for a check of
// a config against storage that is yet to be made.
func (l *Loader) Override(name string, v any) {
	l.loaded[name] = loaded{value: v}
}

// Fact is the value of the fact name: null for a fact the image does not declare, which no rule
// of a built image reads: the build refuses one that does.
func (l *Loader) Fact(name string) (any, error) {
	if f, ok := l.loaded[name]; ok {
		return f.value, f.err
	}
	v, err := l.load(name)
	l.loaded[name] = loaded{value: v, err: err}
	return v, err
}

func (l *Loader) load(name string) (any, error) {
	def, ok := l.Definitions[name]
	if !ok || l.Install {
		return nil, nil
	}
	key := "file " + name
	var stdin []byte
	if def.File == "" {
		var err error
		if stdin, err = l.stdin(def); err != nil {
			return nil, err
		}
		key = "command " + name + "\x00" + string(stdin)
	}
	if f, ok := l.shared[key]; ok {
		return f.value, f.err
	}
	var v any
	var err error
	if def.File != "" {
		v, err = readFile(def.File, def.Fields, def.HashOthers)
	} else {
		v, err = l.command(name, def, stdin)
	}
	l.shared[key] = loaded{value: v, err: err}
	return v, err
}

// readFile is a file's JSON, null when it is missing, with only fields kept of its object when
// fields are given, and its other keys as the hashes of their values with hashOthers.
func readFile(path string, fields []string, hashOthers bool) (any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var v any
	if err := jsonfile.DecodeExact(data, &v); err != nil {
		return nil, fmt.Errorf("%s is not JSON", path)
	}
	if len(fields) == 0 && !hashOthers {
		return v, nil
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s holds no JSON object to keep fields of", path)
	}
	kept := map[string]any{}
	for k, fv := range obj {
		switch {
		case slices.Contains(fields, k):
			kept[k] = fv
		case hashOthers:
			kept[k] = hashOf(fv)
		}
	}
	return kept, nil
}

// hashOf is the hex SHA-256 of a value of a file's object: of a string as it is, and of any other
// value as its JSON, as a Secret's values are hashed.
func hashOf(v any) string {
	s, isString := v.(string)
	if !isString {
		b, _ := json.Marshal(v)
		s = string(b)
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// stdin is what a command fact reads: the config, and the inputs it declares.
func (l *Loader) stdin(def Definition) ([]byte, error) {
	input := map[string]any{}
	maps.Copy(input, l.Input)
	for _, name := range def.Inputs {
		if v, ok := l.Inputs[name]; ok {
			input[name] = v
		}
	}
	return json.Marshal(input)
}

// command runs the command fact name with stdin. What a program writes to standard error goes to
// the journal line by line, under SYSLOG_IDENTIFIER chalkos-fact and CHALKOS_FACT, and why what it
// printed is no JSON goes there too, not into the error, since the program can echo the config it
// reads. Readers read the journal, so of a program that reads an input, such as the fallback
// secret, only the length of what it wrote goes there.
func (l *Loader) command(name string, def Definition, stdin []byte) (any, error) {
	argv := def.Command
	if len(argv) == 0 {
		return nil, errors.New("the fact names no command")
	}
	timeout := l.Timeout
	if timeout == 0 {
		timeout = Timeout
	}
	parent := l.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	counted := &counter{}
	var stderr io.WriteCloser = counted
	if len(def.Inputs) == 0 {
		stderr = &runner.Lines{Emit: l.journal(map[string]string{"CHALKOS_FACT": name})}
	}
	out, err := l.Run.Run(ctx, Command{Name: name, Argv: argv, Secret: slices.Contains(def.Inputs, FallbackSecret)}, stdin, command.MaxOutput, stderr)
	stderr.Close()
	if len(def.Inputs) > 0 && counted.n > 0 {
		status := ""
		if failed, ok := errors.AsType[*command.Error](err); ok {
			status = " failed (" + failed.Status + ") and"
		}
		log.Printf("fact %s: %s%s wrote %d bytes to standard error, which chalkd does not log, since the program reads %s", name, argv[0], status, counted.n, strings.Join(def.Inputs, ", "))
	}
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		return nil, fmt.Errorf("%s did not finish within %s", argv[0], timeout)
	case err != nil:
		if failed, ok := errors.AsType[*command.Error](err); ok && len(def.Inputs) == 0 {
			log.Printf("fact %s: %s failed (%s); journalctl CHALKOS_FACT=%s shows what it wrote to standard error", name, argv[0], failed.Status, name)
		}
		return nil, err
	case len(out) > command.MaxOutput:
		return nil, fmt.Errorf("%s printed more than %d bytes", argv[0], command.MaxOutput)
	}
	var v any
	if err := jsonfile.DecodeExact(out, &v); err != nil {
		log.Printf("fact %s: %s printed no JSON: %v", name, argv[0], err)
		return nil, fmt.Errorf("%s printed no JSON; see the node's journal", argv[0])
	}
	return v, nil
}

// journal is where a command fact's lines go.
func (l *Loader) journal(fields map[string]string) func(runner.Line) {
	if l.Journal != nil {
		return l.Journal(fields)
	}
	return (&runner.Journal{Identifier: "chalkos-fact", Fields: fields}).Emit
}

// counter counts what is written to it.
type counter struct{ n int }

func (c *counter) Write(p []byte) (int, error) {
	c.n += len(p)
	return len(p), nil
}

func (c *counter) Close() error { return nil }
