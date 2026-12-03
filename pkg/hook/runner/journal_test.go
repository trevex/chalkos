package runner

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"testing"

	"github.com/coreos/go-systemd/v22/journal"
)

type entry struct {
	message  string
	priority journal.Priority
	vars     map[string]string
}

func TestJournal(t *testing.T) {
	var sent []entry
	j := &Journal{
		Identifier: "chalkos-hook",
		Fields:     map[string]string{"CHALKOS_CALL_ID": "7f3a91c2", "CHALKOS_HOOK": "echo"},
		Send: func(message string, priority journal.Priority, vars map[string]string) error {
			sent = append(sent, entry{message, priority, vars})
			return nil
		},
	}
	j.Emit(Line{Priority: 4, Message: "lag high", Fields: map[string]string{"BYTES": "5", "CHALKOS_CALL_ID": "forged"}})
	j.Emit(Line{Priority: 6, Message: "plain"})
	if len(sent) != 2 {
		t.Fatalf("%d entries", len(sent))
	}
	for _, e := range sent {
		if e.vars["CHALKOS_CALL_ID"] != "7f3a91c2" || e.vars["CHALKOS_HOOK"] != "echo" || e.vars["SYSLOG_IDENTIFIER"] != "chalkos-hook" {
			t.Errorf("entry %+v", e)
		}
	}
	if sent[0].priority != journal.PriWarning || sent[0].vars["BYTES"] != "5" || sent[0].message != "lag high" {
		t.Errorf("first entry %+v", sent[0])
	}
}

func TestJournalFallsBackToLog(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	calls := 0
	j := &Journal{Identifier: "chalkos-fact", Send: func(string, journal.Priority, map[string]string) error {
		calls++
		return errors.New("no journal")
	}}
	j.Emit(Line{Message: "one"})
	j.Emit(Line{Message: "two"})
	out := buf.String()
	if strings.Count(out, "no journal") != 1 || !strings.Contains(out, "chalkos-fact: one") || !strings.Contains(out, "chalkos-fact: two") {
		t.Errorf("log:\n%s", out)
	}
}
