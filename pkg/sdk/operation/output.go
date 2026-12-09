package operation

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
)

// Sink is where an operation's outputs go.
type Sink interface {
	// Write writes the output o, whose value is text as o's type renders it, and returns where it
	// went for the trail, such as a path; empty leaves no trail line. failed is set for the text of
	// a step that failed, which a sink writes only where a person reads it at once.
	Write(o orchestration.Output, text string, failed bool) (where string, err error)
}

// Files writes outputs as chalkctl run does: to the path Paths names, "-" for Out, else the
// output's file's default path, else Out. A file is not replaced without Overwrite.
type Files struct {
	Paths     map[string]string
	Overwrite bool
	Out       io.Writer
	// Written, when set, receives the absolute path of each output written to a file, by name.
	Written map[string]string
}

// Write writes the output's text to its file, or to Out; a failed step's text goes to Out alone.
func (f Files) Write(o orchestration.Output, text string, failed bool) (string, error) {
	path := f.path(o)
	if path == "-" {
		_, err := fmt.Fprint(f.Out, text)
		return "", err
	}
	if failed {
		return "", nil
	}
	m, err := o.FileMode()
	if err != nil {
		return "", err
	}
	mode := fs.FileMode(m)
	// Without Overwrite the file is created anew, which fails for one that exists, also one
	// another run created meanwhile.
	write := atomicfile.WriteNew
	if f.Overwrite {
		write = atomicfile.WriteFile
	} else if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := write(path, []byte(text), mode); errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("%s exists; pass --overwrite or --%s <another path>", path, orchestration.FlagName(o.Name))
	} else if err != nil {
		return "", err
	}
	if f.Written != nil {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		f.Written[o.Name] = abs
	}
	return fmt.Sprintf("%s (mode %04o)", path, mode), nil
}

// path is where the output o goes: the path Paths names, else its file's default path, else "-",
// Out.
func (f Files) path(o orchestration.Output) string {
	if p := f.Paths[o.Name]; p != "" {
		return p
	}
	if o.File != nil {
		return o.File.Default
	}
	return "-"
}

// printed reports whether o is a text output that Files writes to Out, where the answers'
// messages show already.
func (x *run) printed(o orchestration.Output) bool {
	f, ok := x.Sink.(Files)
	return ok && o.Type == orchestration.OutputText && f.path(o) == "-"
}

// output renders the step's value as the output o and hands it to the sink. A credential's value
// never reaches the trail.
func (x *run) output(o orchestration.Output, v stepValue) error {
	var text string
	switch o.Type {
	case orchestration.OutputTable:
		var columns []string
		if h, ok := v.(hookValue); ok {
			columns = h.columns
		}
		t, err := table(v.data(), columns)
		if err != nil {
			return fmt.Errorf("output %s: %w", o.Name, err)
		}
		text = t
	case orchestration.OutputJSON:
		data, err := json.MarshalIndent(v.data(), "", "  ")
		if err != nil {
			return err
		}
		text = string(data) + "\n"
	default:
		text = textOf(v)
	}
	where, err := x.Sink.Write(o, text, false)
	if err != nil {
		return err
	}
	if where != "" {
		x.trail("wrote %s", where)
	}
	return nil
}

// textOf is the step's value as a text output: its text, ending in a newline.
func textOf(v stepValue) string {
	text := v.text()
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text
}

// table is the rows of v as aligned columns under their names in upper case: v is a list of
// objects, or an object of one such list, as a hook's facts give one. The columns are the rows'
// keys in the order of order, which a hook's facts' schema gives, and the keys it lacks after
// them, sorted.
func table(v any, order []string) (string, error) {
	if m, ok := v.(map[string]any); ok && len(m) == 1 {
		for _, inner := range m {
			v = inner
		}
	}
	rows, ok := v.([]any)
	if !ok {
		return "", errors.New("a table is a list of objects, or an object of one")
	}
	keys := map[string]bool{}
	for _, r := range rows {
		obj, ok := r.(map[string]any)
		if !ok {
			return "", errors.New("a table's rows are objects")
		}
		for k := range obj {
			keys[k] = true
		}
	}
	var columns []string
	for _, k := range order {
		if keys[k] {
			columns = append(columns, k)
			delete(keys, k)
		}
	}
	columns = append(columns, slices.Sorted(maps.Keys(keys))...)
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	var head []string
	for _, c := range columns {
		head = append(head, strings.ToUpper(c))
	}
	fmt.Fprintln(w, strings.Join(head, "\t"))
	for _, r := range rows {
		var cells []string
		for _, c := range columns {
			cells = append(cells, cell(r.(map[string]any)[c]))
		}
		fmt.Fprintln(w, strings.Join(cells, "\t"))
	}
	if err := w.Flush(); err != nil {
		return "", err
	}
	return b.String(), nil
}

// cell is a value in a table: a string as it is, nothing for null, any other value as JSON.
func cell(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	}
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(data)
}
