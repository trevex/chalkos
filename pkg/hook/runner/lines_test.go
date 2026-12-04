package runner

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
)

// recorder records the lines a Lines emits.
type recorder struct {
	mu    sync.Mutex
	lines []Line
}

func (r *recorder) emit(l Line) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, l)
}

func (r *recorder) messages() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var m []string
	for _, l := range r.lines {
		m = append(m, l.Message)
	}
	return m
}

func TestLines(t *testing.T) {
	var r recorder
	l := &Lines{Emit: r.emit}
	long := strings.Repeat("x", 5000)
	for _, w := range []string{"a\nb", "c\n", long, "\n"} {
		if n, err := l.Write([]byte(w)); n != len(w) || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	got := r.messages()
	want := []string{"a", "bc", long[:MaxLine] + " [cut]"}
	if len(got) != len(want) {
		t.Fatalf("lines %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %.40q, want %.40q", i, got[i], want[i])
		}
	}
	l.Write([]byte("last"))
	l.Close()
	if got := r.messages(); got[len(got)-1] != "last" {
		t.Errorf("Close emitted %q", got[len(got)-1])
	}
}

// Command facts keep every line, however fast they come.
func TestLinesKeepsABurst(t *testing.T) {
	var r recorder
	l := &Lines{Emit: r.emit}
	var b strings.Builder
	for i := range 500 {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	l.Write([]byte(b.String()))
	if got := r.messages(); len(got) != 500 || got[499] != "line 499" {
		t.Errorf("%d lines, the last %q", len(got), got[len(got)-1])
	}
}

// Cut never splits a character and turns invalid UTF-8 into U+FFFD.
func TestCut(t *testing.T) {
	long := strings.Repeat("x", MaxLine-1) + "é" + "tail"
	if got := Cut(long); got != strings.Repeat("x", MaxLine-1)+" [cut]" {
		t.Errorf("a character across the cut: %q", got[MaxLine-10:])
	}
	if got := Cut("a\xffb"); got != "a\uFFFDb" {
		t.Errorf("invalid UTF-8: %q", got)
	}
	if got := Cut(strings.Repeat("y", MaxLine)); got != strings.Repeat("y", MaxLine) {
		t.Errorf("a line of MaxLine bytes was cut")
	}
}

// Log masks its whole text before it splits it into lines: a credential holding a newline is
// masked whole, and every line of it also on its own.
func TestLogMasksMultiLineCredentials(t *testing.T) {
	key := "-----BEGIN KEY-----\nprivate-A\nprivate-B\n-----END KEY-----"
	var l Log
	fmt.Fprintf(&l, "key:\n%s\nagain private-B\n", key)
	got := messages(l.Lines(NewMask([]string{key})))
	want := []string{"key:", Redacted, "again " + Redacted}
	if !slices.Equal(got, want) {
		t.Errorf("lines %q, want %q", got, want)
	}
}

// A credential that JSON escapes, in a nested attribute, is masked once the line is decoded.
func TestLogMasksDecodedJSON(t *testing.T) {
	secret := `p"w\d`
	var l Log
	fmt.Fprintln(&l, `{"level":"INFO","msg":"login p\"w\\d","details":{"token":"p\"w\\d","list":["\u0070\"w\\d"]},"p\"w\\d":1}`)
	fmt.Fprintln(&l, `["p\"w\\d"]`)
	lines := l.Lines(NewMask([]string{secret}))
	for _, line := range lines {
		if strings.Contains(fmt.Sprint(line), "w\\") {
			t.Errorf("the credential shows: %+v", line)
		}
	}
	if got := lines[0]; got.Message != "login "+Redacted || got.Fields["DETAILS"] != `{"list":["`+Redacted+`"],"token":"`+Redacted+`"}` {
		t.Errorf("the slog line %+v", got)
	}
	if got := lines[1].Message; got != `["`+Redacted+`"]` {
		t.Errorf("a JSON line %q", got)
	}
}

// A line is masked whole before it is cut, so a credential that masking moves within the cut is
// masked all the same, and one the cut would split shows no part.
func TestLogMasksBeforeTheCut(t *testing.T) {
	secret := strings.Repeat("s", 64)
	var l Log
	fmt.Fprintln(&l, strings.Repeat(secret, 26)+strings.Repeat("x", 3510)+secret)
	fmt.Fprintln(&l, strings.Repeat("x", MaxLine-10)+secret+"tail")
	lines := l.Lines(NewMask([]string{secret}))
	if got := lines[0].Message; strings.Contains(got, "s") || !strings.HasSuffix(got, Redacted) {
		t.Errorf("line ends %q", got[len(got)-40:])
	}
	if got := lines[1].Message; strings.Contains(got, "s") || !strings.HasSuffix(got, "<redacted  [cut]") {
		t.Errorf("line ends %q", got[len(got)-40:])
	}
}

// Log keeps MaxLog bytes, drops the line the bound cuts in two, which may end in part of a
// credential, and notes what it dropped.
func TestLogBounded(t *testing.T) {
	var l Log
	line := strings.Repeat("z", 1023) + "\n"
	for range MaxLog/len(line) - 1 {
		l.Write([]byte(line))
	}
	l.Write([]byte(strings.Repeat("y", 1020) + "secret\n"))
	got := l.Lines(NewMask([]string{"secret"}))
	last := got[len(got)-1]
	if len(got) != MaxLog/len(line) || last.Priority != 4 || last.Message != "chalkos: the log is longer than 1048576 bytes; the last 1027 bytes are dropped" {
		t.Errorf("%d lines, the last %+v", len(got), last)
	}
	for _, line := range got {
		if strings.Contains(line.Message, "secr") {
			t.Errorf("the line cut by the bound shows: %q", line.Message)
		}
	}
}

func messages(lines []Line) []string {
	var m []string
	for _, l := range lines {
		m = append(m, l.Message)
	}
	return m
}

func TestLinesJSON(t *testing.T) {
	for in, want := range map[string]Line{
		`{"level":"WARN","msg":"lag high","bytes":5}`:      {Priority: 4, Message: "lag high", Fields: map[string]string{"BYTES": "5"}},
		`{"level":"ERROR","msg":"e","time":"t"}`:           {Priority: 3, Message: "e", Fields: map[string]string{}},
		`{"level":"INFO","msg":"i"}`:                       {Priority: 6, Message: "i", Fields: map[string]string{}},
		`{"level":"DEBUG","msg":"d","a.b-c":"x","_u":1}`:   {Priority: 7, Message: "d", Fields: map[string]string{"A_B_C": "x", "X_U": "1"}},
		`{"level":"INFO","msg":"n","9x":true,"o":{"k":1}}`: {Priority: 6, Message: "n", Fields: map[string]string{"X9X": "true", "O": `{"k":1}`}},
		`{"level":"INFO","msg":"h","html":{"a":"<b>&"}}`:   {Priority: 6, Message: "h", Fields: map[string]string{"HTML": `{"a":"<b>&"}`}},
		`not json`: {Priority: 6, Message: "not json"},
		`[1,2]`:    {Priority: 6, Message: "[1,2]"},
	} {
		got := parseLine(in, Mask{})
		if got.Priority != want.Priority || got.Message != want.Message || !maps.Equal(got.Fields, want.Fields) {
			t.Errorf("parseLine(%s) = %+v, want %+v", in, got, want)
		}
	}
}

// An attribute cannot set a field the journal or chalkd sets: it takes the prefix X_.
func TestLinesFieldsCannotForge(t *testing.T) {
	got := parseLine(`{"level":"INFO","msg":"m","MESSAGE":"a","priority":"0","message_id":"x","syslog_identifier":"sshd","code_file":"f","chalkos_call_id":"forged","Chalkos-Hook":"h","unit":"u","object_pid":"1","messages":"ok"}`, Mask{})
	want := map[string]string{"X_MESSAGE": "a", "X_PRIORITY": "0", "X_MESSAGE_ID": "x", "X_SYSLOG_IDENTIFIER": "sshd", "X_CODE_FILE": "f",
		"X_CHALKOS_CALL_ID": "forged", "X_CHALKOS_HOOK": "h", "X_UNIT": "u", "X_OBJECT_PID": "1", "MESSAGES": "ok"}
	if !maps.Equal(got.Fields, want) {
		t.Errorf("fields %v, want %v", got.Fields, want)
	}
}
