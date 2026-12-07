package operation

import (
	"encoding/json"
	"errors"
	"fmt"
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

// output writes the step's value as the output o: to the path Outputs names, else its file's
// default path, else standard output. A file is not replaced without Overwrite. A credential's
// value never reaches the trail.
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
		text = v.text()
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
	}
	path := x.outputPath(o)
	if path == "-" {
		_, err := fmt.Fprint(x.Out, text)
		return err
	}
	m, err := o.FileMode()
	if err != nil {
		return err
	}
	mode := fs.FileMode(m)
	// Without --overwrite the file is created anew, which fails for one that exists, also one
	// another run created meanwhile.
	write := atomicfile.WriteNew
	if x.Overwrite {
		write = atomicfile.WriteFile
	} else if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := write(path, []byte(text), mode); errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s exists; pass --overwrite or --%s <another path>", path, orchestration.FlagName(o.Name))
	} else if err != nil {
		return err
	}
	x.trail("wrote %s (mode %04o)", path, mode)
	return nil
}

// outputPath is where the output o goes: the path Outputs names, else its file's default path,
// else "-", standard output.
func (x *run) outputPath(o orchestration.Output) string {
	if path := x.Outputs[o.Name]; path != "" {
		return path
	}
	if o.File != nil {
		return o.File.Default
	}
	return "-"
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
