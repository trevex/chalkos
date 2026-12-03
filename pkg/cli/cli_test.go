package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// tree is a root with a group and leaves that take one argument, a required flag, and fail, one
// of them after cobra's own check of its arguments.
func tree(stderr *bytes.Buffer) *cobra.Command {
	root := Root(&cobra.Command{Use: "tool", TraverseChildren: true})
	group := Group(&cobra.Command{Use: "group"})
	one := &cobra.Command{Use: "one <arg>", Args: ExactArgs(1), RunE: func(*cobra.Command, []string) error { return nil }}
	one.Flags().String("name", "", "")
	required := &cobra.Command{Use: "required", Args: NoArgs, RunE: func(*cobra.Command, []string) error { return nil }}
	required.Flags().String("name", "", "")
	required.MarkFlagRequired("name")
	fail := &cobra.Command{Use: "fail", Args: RangeArgs(0, 1), RunE: func(*cobra.Command, []string) error { return errors.New("failed") }}
	joined := &cobra.Command{Use: "joined <arg>", Args: cobra.ExactArgs(1), RunE: func(*cobra.Command, []string) error {
		return errors.Join(errors.New("first"), errors.New("second"))
	}}
	group.AddCommand(one)
	root.AddCommand(group, required, fail, joined)
	root.SetOut(&bytes.Buffer{})
	root.SetErr(stderr)
	return root
}

func TestExecute(t *testing.T) {
	for args, want := range map[string]int{
		"group one a": 0, "required --name x": 0, "fail": 1, "fail a": 1, "--help": 0,
		"": 2, "bogus": 2, "group": 2, "group bogus": 2, "--bogus": 2, "group --name x one a": 2,
		"group one": 2, "group one a b": 2, "group one a --bogus": 2, "required": 2, "required a --name x": 2,
		"fail a b": 2, "joined a": 1, "joined": 2, "joined a b": 2,
	} {
		var stderr bytes.Buffer
		root := tree(&stderr)
		root.SetArgs(strings.Fields(args))
		if got := Execute(context.Background(), root, Options{}); got != want {
			t.Errorf("tool %s exits with %d, want %d:\n%s", args, got, want, stderr.String())
		}
		if usage := strings.Contains(stderr.String(), "Usage:"); usage != (want == 2) {
			t.Errorf("tool %s prints the usage: %t, want %t:\n%s", args, usage, want == 2, stderr.String())
		}
	}
}

func TestExecuteMessages(t *testing.T) {
	for args, want := range map[string]string{
		"":          "Usage:\n  tool [flags]\n  tool [command]\n",
		"fail":      "tool: failed\n",
		"group one": "tool: usage: accepts 1 arg(s), received 0\nUsage:\n  tool group one <arg> [flags]\n",
		"required":  "tool: usage: required flag(s) \"name\" not set\nUsage:\n  tool required [flags]\n",
		"grop one":  "tool: usage: unknown command \"grop\" for \"tool\"\n\nDid you mean this?\n\tgroup\nUsage:",
	} {
		var stderr bytes.Buffer
		root := tree(&stderr)
		root.SetArgs(strings.Fields(args))
		Execute(context.Background(), root, Options{})
		if !strings.HasPrefix(stderr.String(), want) {
			t.Errorf("tool %s prints %q, want it to start with %q", args, stderr.String(), want)
		}
	}
}

// An error after the context ended exits with 130 when the tree is interruptible.
func TestExecuteInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, c := range []struct {
		args string
		opts Options
		want int
	}{
		{"fail", Options{Interruptible: true}, 130},
		{"fail", Options{}, 1},
		{"group one a", Options{Interruptible: true}, 0},
	} {
		root := tree(&bytes.Buffer{})
		root.SetArgs(strings.Fields(c.args))
		if got := Execute(ctx, root, c.opts); got != c.want {
			t.Errorf("tool %s with %+v exits with %d, want %d", c.args, c.opts, got, c.want)
		}
	}
}

// A Status ends the command with its exit status and prints nothing.
func TestExecuteStatus(t *testing.T) {
	var stderr bytes.Buffer
	root := tree(&stderr)
	root.AddCommand(&cobra.Command{Use: "status", RunE: func(*cobra.Command, []string) error {
		return fmt.Errorf("wrapped: %w", Status(124))
	}})
	root.SetArgs([]string{"status"})
	if got := Execute(context.Background(), root, Options{}); got != 124 || stderr.Len() != 0 {
		t.Errorf("tool status exits with %d and prints %q, want 124 and nothing", got, stderr.String())
	}
}

func TestUsagef(t *testing.T) {
	err := Usagef("pass %s", "--name")
	if !errors.Is(err, ErrUsage) || err.Error() != "usage: pass --name" {
		t.Errorf("Usagef = %v", err)
	}
}

func TestEnum(t *testing.T) {
	type step string
	s := step("b")
	v := Enum(&s, "step", "a", "b", "c")
	if v.String() != "b" || v.Type() != "step" {
		t.Errorf("Enum = %q of type %q", v.String(), v.Type())
	}
	if err := v.Set("c"); err != nil || s != "c" {
		t.Errorf("Set(c) = %v, leaves %q", err, s)
	}
	if err := v.Set("d"); err == nil || err.Error() != "want a, b or c" || s != "c" {
		t.Errorf("Set(d) = %v, leaves %q", err, s)
	}
}

// With SplitJoined, each error a failed command joins is printed on a line of its own; a usage
// error stays on one line.
func TestExecuteSplitJoined(t *testing.T) {
	for _, c := range []struct {
		args string
		opts Options
		want string
	}{
		{"joined a", Options{SplitJoined: true}, "tool: first\ntool: second\n"},
		{"joined a", Options{}, "tool: first\nsecond\n"},
		{"joined", Options{SplitJoined: true}, "tool: usage: accepts 1 arg(s), received 0\nUsage:"},
	} {
		var stderr bytes.Buffer
		root := tree(&stderr)
		root.SetArgs(strings.Fields(c.args))
		Execute(context.Background(), root, c.opts)
		if !strings.HasPrefix(stderr.String(), c.want) {
			t.Errorf("tool %s with %+v prints %q, want it to start with %q", c.args, c.opts, stderr.String(), c.want)
		}
	}
}

// An Exit ends with its own status and prints each error it joins on a line of its own, unless
// the command was interrupted.
func TestExecuteExit(t *testing.T) {
	for _, c := range []struct {
		interrupted bool
		want        int
	}{{false, 75}, {true, 130}} {
		var stderr bytes.Buffer
		root := tree(&stderr)
		root.AddCommand(&cobra.Command{Use: "exit", RunE: func(*cobra.Command, []string) error {
			return fmt.Errorf("wrapped: %w", &Exit{Status: 75, Err: errors.Join(errors.New("first"), errors.New("second"))})
		}})
		root.SetArgs([]string{"exit"})
		ctx, cancel := context.WithCancel(context.Background())
		if c.interrupted {
			cancel()
		}
		got := Execute(ctx, root, Options{Interruptible: true})
		cancel()
		if got != c.want || stderr.String() != "tool: first\ntool: second\n" {
			t.Errorf("interrupted %v: status %d, stderr %q", c.interrupted, got, stderr.String())
		}
	}
}
