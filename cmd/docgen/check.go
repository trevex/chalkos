package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// shellLanguages are the code blocks whose commands are checked; a block without a language,
// also one with attributes alone, counts as shell.
var shellLanguages = []string{"", "sh", "bash", "shell", "zsh", "console", "shell-session"}

// check returns an error naming each chalkctl, chalklab, chalkbuild or chalkcfg command in the
// docs' shell blocks under dir that runs a command or passes a flag the programs do not have.
// newRoots returns fresh trees, as parsing changes a tree's flags.
func check(newRoots func() []*cobra.Command, dir string) error {
	var problems []string
	err := eachBlock(dir, shellLanguages, func(path string, b codeBlock) error {
		for _, inv := range invocations(b) {
			if err := checkInvocation(newRoots(), inv.args); err != nil {
				problems = append(problems, fmt.Sprintf("%s:%d: %s: %v", path, inv.line, strings.Join(inv.args, " "), err))
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return errors.New("commands in the documentation that chalkctl, chalklab, chalkbuild and chalkcfg do not have:\n" + strings.Join(problems, "\n"))
	}
	return nil
}

// invocation is a command line that runs chalkctl, chalklab, chalkbuild or chalkcfg: the program
// and its arguments.
type invocation struct {
	line int
	args []string
}

// programNames are the programs whose commands are checked.
var programNames = []string{"chalkctl", "chalklab", "chalkbuild", "chalkcfg"}

// invocations returns the chalkctl, chalklab, chalkbuild and chalkcfg command lines of a block.
// Lines continued with a backslash are joined, and a $ prompt is dropped; in a console block, only
// lines with a $ prompt are commands, and the lines they continue on may start with a > prompt.
func invocations(b codeBlock) []invocation {
	console := b.lang == "console" || b.lang == "shell-session"
	var invs []invocation
	for i := 0; i < len(b.lines); i++ {
		start := b.first + i
		line := strings.TrimSpace(b.lines[i])
		for strings.HasSuffix(line, "\\") && i+1 < len(b.lines) {
			i++
			next := strings.TrimSpace(b.lines[i])
			if console {
				next = strings.TrimPrefix(next, "> ")
			}
			line = strings.TrimSuffix(line, "\\") + " " + next
		}
		if console {
			rest, ok := strings.CutPrefix(line, "$ ")
			if !ok {
				continue
			}
			line = rest
		} else {
			line = strings.TrimPrefix(line, "$ ")
		}
		for _, cmd := range commands(line) {
			if args := program(cmd); args != nil {
				invs = append(invs, invocation{line: start, args: args})
			}
		}
	}
	return invs
}

// wrapper is a program that runs the command after its options: valued are the options that take
// the next word as their value, operands the words between the options and the command.
type wrapper struct {
	valued   []string
	operands int
}

// wrappers are the programs that run the command after them.
var wrappers = map[string]wrapper{
	"sudo": {valued: []string{
		"-u", "-g", "-C", "-D", "-h", "-p", "-r", "-t", "-T", "-U", "-R",
		"--user", "--group", "--close-from", "--chdir", "--host", "--prompt", "--role", "--type",
		"--command-timeout", "--other-user", "--chroot",
	}},
	"env":     {valued: []string{"-u", "-C", "-S", "--unset", "--chdir", "--split-string"}},
	"time":    {valued: []string{"-f", "-o", "--format", "--output"}},
	"timeout": {valued: []string{"-s", "-k", "--signal", "--kill-after"}, operands: 1},
	"watch":   {valued: []string{"-n", "-q", "--interval", "--equexit"}},
	"exec":    {valued: []string{"-a"}},
}

// program returns the name of one of programNames and its arguments when cmd runs one of them:
// directly, after variables set for it, through a wrapper, with nix run from a flake or in nix
// develop.
func program(cmd []string) []string {
	for len(cmd) > 0 {
		w := cmd[0]
		wr, isWrapper := wrappers[w]
		switch {
		case strings.Contains(w, "=") && !strings.HasPrefix(w, "-"):
			cmd = cmd[1:]
		case isWrapper:
			cmd = cmd[1:]
			for len(cmd) > 0 && strings.HasPrefix(cmd[0], "-") {
				opt := cmd[0]
				cmd = cmd[1:]
				if opt == "--" {
					break
				}
				if slices.Contains(wr.valued, opt) && len(cmd) > 0 {
					cmd = cmd[1:]
				}
			}
			cmd = cmd[min(wr.operands, len(cmd)):]
			// watch runs a single argument with sh -c.
			if w == "watch" && len(cmd) == 1 {
				if cmds := simpleCommands(words(cmd[0])); len(cmds) > 0 {
					cmd = cmds[0]
				}
			}
		case w == "nix" && len(cmd) > 1 && cmd[1] == "run":
			// nix run [options] <flake>#<program> [-- arguments]
			for i, a := range cmd[2:] {
				if _, name, ok := strings.Cut(a, "#"); ok && slices.Contains(programNames, name) {
					args := cmd[3+i:]
					if len(args) > 0 && args[0] == "--" {
						args = args[1:]
					}
					return append([]string{name}, args...)
				}
			}
			return nil
		case w == "nix" && len(cmd) > 1 && cmd[1] == "develop":
			// nix develop [options] [installable] (-c | --command) <command>
			i := slices.IndexFunc(cmd, func(a string) bool { return a == "-c" || a == "--command" })
			if i < 0 {
				return nil
			}
			cmd = cmd[i+1:]
		case slices.Contains(programNames, filepath.Base(w)):
			return append([]string{filepath.Base(w)}, cmd[1:]...)
		default:
			return nil
		}
	}
	return nil
}

// readerCommands are the commands that read a node or the cluster and run with a client file of
// any role. The documentation passes them no --secrets, so readers copy a client file, not the
// OS CA's key, into their everyday commands. disks with --address alone reaches a machine in
// maintenance mode, which reads no default client file, so it may take --secrets.
var readerCommands = []string{
	"chalkctl status", "chalkctl logs", "chalkctl disks", "chalkctl node diag", "chalkctl node routes",
	"chalkctl etcd members", "chalkctl registry list",
}

// checkInvocation checks that a program has the command args name and the flags they pass, and
// that a reader command passes no --secrets. Positional arguments and flag values are not
// checked: documentation writes placeholders.
func checkInvocation(roots []*cobra.Command, args []string) error {
	var root *cobra.Command
	for _, r := range roots {
		if r.Name() == args[0] {
			root = r
		}
	}
	if root == nil {
		return fmt.Errorf("no program %s", args[0])
	}
	cmd, rest, err := root.Find(args[1:])
	if err != nil {
		return err
	}
	if cmd.CommandPath() == "chalkctl run" {
		// A flavor's operations and their flags come from its images' descriptor, which a
		// chalkctl without fleet documents does not have.
		return nil
	}
	cmd.InitDefaultHelpFlag()
	fs := cmd.Flags()
	secrets, positional := false, false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		switch {
		case arg == "--":
			positional = positional || i+1 < len(rest)
			i = len(rest)
		case strings.HasPrefix(arg, "--"):
			name, _, hasValue := strings.Cut(arg[2:], "=")
			f := fs.Lookup(name)
			if f == nil {
				return fmt.Errorf("%s has no flag --%s", cmd.CommandPath(), name)
			}
			secrets = secrets || name == "secrets"
			if !hasValue && f.NoOptDefVal == "" {
				if i+1 == len(rest) {
					return fmt.Errorf("--%s of %s needs a value", name, cmd.CommandPath())
				}
				i++
			}
		case strings.HasPrefix(arg, "-") && len(arg) > 1:
			// pflag reads -abc as -a -b -c; a flag that takes a value takes the rest of the word,
			// or the next word. A long flag's name after one dash is a mistake, though.
			if name, _, _ := strings.Cut(arg[1:], "="); len(name) > 1 && fs.Lookup(name) != nil {
				return fmt.Errorf("%s has no flag %s; long flags start with --", cmd.CommandPath(), arg)
			}
			shorts := arg[1:]
			for j := 0; j < len(shorts); j++ {
				f := fs.ShorthandLookup(shorts[j : j+1])
				if f == nil {
					return fmt.Errorf("%s has no flag -%c", cmd.CommandPath(), shorts[j])
				}
				if j+1 < len(shorts) && shorts[j+1] == '=' {
					break
				}
				if f.NoOptDefVal == "" {
					if j+1 == len(shorts) {
						if i+1 == len(rest) {
							return fmt.Errorf("-%c of %s needs a value", shorts[j], cmd.CommandPath())
						}
						i++
					}
					break
				}
			}
		case cmd.HasAvailableSubCommands():
			return fmt.Errorf("%s has no command %q", cmd.CommandPath(), arg)
		default:
			positional = true
		}
	}
	path := cmd.CommandPath()
	if secrets && slices.Contains(readerCommands, path) && (path != "chalkctl disks" || positional) {
		return fmt.Errorf("%s runs with a client file; pass --secrets only to a command that needs the secrets file", path)
	}
	return nil
}
