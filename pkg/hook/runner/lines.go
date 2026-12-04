// Package runner runs hook programs as transient systemd units, one process per call, and turns
// what a program writes to standard error into journal entries of its call, line by line as it
// comes.
package runner

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// MaxLine is the longest log line re-emitted, in bytes; a longer one is cut.
const MaxLine = 4096

// maxPending is how much of a line Lines reads, in bytes: a JSON line up to it is decoded whole
// before its message and fields are cut.
const maxPending = 64 << 10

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

// Lines is an io.Writer that splits what a hook or a command fact's program writes into lines as
// they come, parses each and hands it to Emit. Close emits a last line without a newline.
type Lines struct {
	Emit func(Line)

	mu sync.Mutex
	// pending is the line so far, kept a byte past maxPending, so Cut sees that it is longer.
	pending []byte
}

func (l *Lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for rest := p; len(rest) > 0; {
		chunk, after, newline := bytes.Cut(rest, []byte{'\n'})
		room := max(maxPending+1-len(l.pending), 0)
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
	line := parseLine(string(l.pending))
	l.pending = l.pending[:0]
	l.Emit(line)
}

// parseLine reads a line into its priority, message and fields, each cut at MaxLine. A line slog's
// JSON handler wrote gets the priority of its level, its msg as the message and its other
// attributes as journal fields; any other line is a message of priority 6 (info).
func parseLine(s string) Line {
	var v any
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil || dec.More() {
		return Line{Priority: 6, Message: Cut(s)}
	}
	m, ok := v.(map[string]any)
	msg, isMsg := m["msg"].(string)
	if !ok || !isMsg {
		return Line{Priority: 6, Message: Cut(s)}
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
