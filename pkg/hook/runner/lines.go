// Package runner runs hook programs as transient systemd units, one process per call, and turns
// what a program writes to standard error into journal entries of its call, with every credential
// masked.
package runner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// MaxLine is the longest log line re-emitted, in bytes; a longer one is cut.
const MaxLine = 4096

// MaxLog is how much of a hook call's log Log keeps, in bytes.
const MaxLog = 1 << 20

// TailLines is how many of a call's last lines RunResponse.log_tail holds.
const TailLines = 20

// Line is a log line of a hook: its syslog priority, message and fields.
type Line struct {
	Priority int
	Message  string
	Fields   map[string]string
}

// Cut is s as valid UTF-8, invalid bytes turned into U+FFFD, cut at MaxLine bytes, never inside
// a character, and ending in " [cut]" when it is longer.
func Cut(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) <= MaxLine {
		return s
	}
	i := MaxLine
	for !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i] + " [cut]"
}

// Lines is an io.Writer that splits what a command fact's program writes into lines as they come,
// cuts each at MaxLine and hands it to Emit. Close emits a last line without a newline.
type Lines struct {
	Emit func(Line)

	mu sync.Mutex
	// pending is the line so far, kept a byte past MaxLine, so Cut sees that it is longer.
	pending []byte
}

func (l *Lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for rest := p; len(rest) > 0; {
		chunk, after, newline := bytes.Cut(rest, []byte{'\n'})
		room := max(MaxLine+1-len(l.pending), 0)
		l.pending = append(l.pending, chunk[:min(len(chunk), room)]...)
		if !newline {
			break
		}
		l.flush()
		rest = after
	}
	return len(p), nil
}

// Close emits what is left without a newline.
func (l *Lines) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.pending) > 0 {
		l.flush()
	}
	return nil
}

func (l *Lines) flush() {
	line := parseLine(string(l.pending), Mask{})
	l.pending = l.pending[:0]
	l.Emit(line)
}

// Log is an io.Writer that keeps what a hook call writes to standard error, up to MaxLog bytes,
// for Lines to read once the call's credentials are known.
type Log struct {
	mu      sync.Mutex
	buf     []byte
	dropped int
}

func (l *Log) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := min(len(p), MaxLog-len(l.buf))
	l.buf = append(l.buf, p[:n]...)
	l.dropped += len(p) - n
	return len(p), nil
}

// Lines are the log's lines with every credential of mask masked, each cut at MaxLine. It masks
// the whole log before it splits it, so a credential that holds a newline is masked whole, and
// masks the strings of a JSON line again once they are decoded, so one that JSON escapes is masked
// too. A log longer than MaxLog loses the line the bound cuts in two, which may end in part of a
// credential, and ends in a line that says how much was dropped.
func (l *Log) Lines(mask Mask) []Line {
	l.mu.Lock()
	defer l.mu.Unlock()
	data, dropped := l.buf, l.dropped
	if dropped > 0 {
		keep := bytes.LastIndexByte(data, '\n') + 1
		data, dropped = data[:keep], dropped+len(data)-keep
	}
	var lines []Line
	for s := range strings.Lines(mask.String(string(data))) {
		lines = append(lines, parseLine(strings.TrimSuffix(s, "\n"), mask))
	}
	if dropped > 0 {
		lines = append(lines, Line{Priority: 4, Message: fmt.Sprintf("chalkos: the log is longer than %d bytes; the last %d bytes are dropped", MaxLog, dropped)})
	}
	return lines
}

// parseLine reads a line, its credentials masked, into its priority, message and fields, each
// cut at MaxLine. A JSON line is decoded and the strings in it masked, keys too, before it is
// encoded again: a line slog's JSON handler wrote gets the priority of its level, its msg as the
// message and its other attributes as journal fields; any other line is a message of priority 6
// (info).
func parseLine(s string, mask Mask) Line {
	var v any
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil || dec.More() {
		return Line{Priority: 6, Message: Cut(s)}
	}
	v = maskJSON(v, mask)
	m, ok := v.(map[string]any)
	msg, isMsg := m["msg"].(string)
	if !ok || !isMsg {
		return Line{Priority: 6, Message: Cut(encode(v))}
	}
	line := Line{Priority: 6, Message: Cut(msg), Fields: map[string]string{}}
	if level, ok := m["level"].(string); ok {
		switch {
		case strings.HasPrefix(level, "ERROR"):
			line.Priority = 3
		case strings.HasPrefix(level, "WARN"):
			line.Priority = 4
		case strings.HasPrefix(level, "DEBUG"):
			line.Priority = 7
		}
	}
	for k, v := range m {
		switch k {
		case "level", "msg", "time":
			continue
		}
		value, ok := v.(string)
		if !ok {
			value = encode(v)
		}
		line.Fields[fieldName(k)] = Cut(value)
	}
	return line
}

// maskJSON is a decoded JSON value with every string in it masked, the keys of its objects too.
func maskJSON(v any, mask Mask) any {
	switch v := v.(type) {
	case string:
		return mask.String(v)
	case []any:
		for i, e := range v {
			v[i] = maskJSON(e, mask)
		}
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			out[mask.String(k)] = maskJSON(e, mask)
		}
		return out
	}
	return v
}

// encode is v as compact JSON, without escaping HTML.
func encode(v any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
	return strings.TrimSuffix(b.String(), "\n")
}

// reservedFields are journal fields a hook's attribute must not set, and reservedPrefixes the
// prefixes of such fields: the journal's own and chalkd's call fields.
var (
	reservedFields   = []string{"MESSAGE", "MESSAGE_ID", "PRIORITY", "ERRNO", "DOCUMENTATION", "TID", "UNIT", "USER_UNIT", "INVOCATION_ID", "USER_INVOCATION_ID"}
	reservedPrefixes = []string{"SYSLOG_", "CODE_", "CHALKOS_", "OBJECT_", "COREDUMP_"}
)

// fieldName is an attribute's name as a journal field: upper case, characters other than A-Z, 0-9
// and _ replaced by _, and X before a leading _ or digit, which the journal refuses or keeps for
// itself. A name the journal or chalkd sets itself takes the prefix X_, so a hook cannot forge it.
func fieldName(k string) string {
	b := []byte(strings.ToUpper(k))
	for i, c := range b {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			b[i] = '_'
		}
	}
	name := string(b)
	switch {
	case len(b) == 0 || b[0] == '_' || b[0] >= '0' && b[0] <= '9':
		return "X" + name
	case slices.Contains(reservedFields, name), slices.ContainsFunc(reservedPrefixes, func(p string) bool { return strings.HasPrefix(name, p) }):
		return "X_" + name
	}
	return name
}
