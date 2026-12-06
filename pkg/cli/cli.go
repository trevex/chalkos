// Package cli holds what chalkctl, chalkd, chalklab, chalkbuild and chalkcfg share around their
// cobra command trees: usage errors, the root and group commands, positional argument checks,
// enum flags and Execute, which prints a command's error and returns its exit status.
// Flavors outside chalkos use it so their commands behave as chalkos's do.
package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// ErrUsage is the error of a command line the command tree does not take. Execute prints the
// command's usage after it and exits with 2.
var ErrUsage = errors.New("usage")

// Usagef is a usage error with the formatted message.
func Usagef(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrUsage}, args...)...)
}

// usage wraps a non-nil err in ErrUsage.
func usage(err error) error {
	if err == nil || errors.Is(err, ErrUsage) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUsage, err)
}

// Status is the error of a command that said why it failed itself: Execute prints nothing more
// and exits with the status, as a diagnostic that mirrors another tool's statuses does.
type Status int

func (s Status) Error() string { return "exit status " + strconv.Itoa(int(s)) }

// Exit is the error of a command that ends with a status of its own, as chalkctl's 75 when another
// run took over its cluster. Execute prints Err as it prints any error, each error Err joins on a
// line of its own, and exits with Status, or 130 when the command was interrupted.
type Exit struct {
	Status int
	Err    error
}

func (e *Exit) Error() string { return e.Err.Error() }
func (e *Exit) Unwrap() error { return e.Err }

// Root makes root a Group at the root of a tree that Execute runs. Every flag error is a usage
// error, and cobra prints nothing, since Execute prints errors and the usage.
func Root(root *cobra.Command) *cobra.Command {
	root.SilenceErrors = true
	root.SilenceUsage = true
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usage(err) })
	return Group(root)
}

// Group makes cmd a command that only holds subcommands: run alone, or with one it does not have,
// it is a usage error.
func Group(cmd *cobra.Command) *cobra.Command {
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			msg := fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath())
			if cmd.SuggestionsMinimumDistance <= 0 {
				cmd.SuggestionsMinimumDistance = 2 // cobra's default
			}
			if s := cmd.SuggestionsFor(args[0]); len(s) > 0 && !cmd.DisableSuggestions {
				msg += "\n\nDid you mean this?\n\t" + strings.Join(s, "\n\t")
			}
			return Usagef("%s", msg)
		}
		return nil
	}
	cmd.RunE = func(*cobra.Command, []string) error { return ErrUsage }
	return cmd
}

// NoArgs refuses positional arguments with a usage error.
func NoArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 && !cmd.HasSubCommands() {
		return Usagef("%s takes no arguments", cmd.CommandPath())
	}
	return usage(cobra.NoArgs(cmd, args))
}

// ExactArgs refuses all but n positional arguments with a usage error.
func ExactArgs(n int) cobra.PositionalArgs {
	return wrap(cobra.ExactArgs(n))
}

// RangeArgs refuses fewer than min or more than max positional arguments with a usage error.
func RangeArgs(min, max int) cobra.PositionalArgs {
	return wrap(cobra.RangeArgs(min, max))
}

// MinimumNArgs refuses fewer than n positional arguments with a usage error.
func MinimumNArgs(n int) cobra.PositionalArgs {
	return wrap(cobra.MinimumNArgs(n))
}

func wrap(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error { return usage(check(cmd, args)) }
}

// Options change how Execute ends.
type Options struct {
	// Interruptible makes a command whose context ended exit with 130, as after SIGINT, whatever
	// its error.
	Interruptible bool
	// SplitJoined prints each error that an error other than a usage error joins on a line of its
	// own, after the root's name, as a log prints them.
	SplitJoined bool
}

// Execute runs the command tree of root with ctx, prints its error and returns the exit status:
// 0 after success, a Status's own without a word, 2 and the command's usage after a usage error,
// an Exit's own status, 1 after another error, and with opts.Interruptible 130 after an error once
// ctx ended.
func Execute(ctx context.Context, root *cobra.Command, opts Options) int {
	cmd, err := root.ExecuteContextC(ctx)
	if err == nil {
		return 0
	}
	if s, ok := errors.AsType[Status](err); ok {
		return int(s)
	}
	if isUsage(cmd, err) {
		err = usage(err)
	}
	status := 1
	exit, isExit := errors.AsType[*Exit](err)
	switch {
	// A command Ctrl-C ended exits as after SIGINT, also where its error does not say so, as
	// age's error for an SSH key's passphrase does not.
	case opts.Interruptible && ctx.Err() != nil:
		status = 130
	case errors.Is(err, ErrUsage):
		status = 2
	case isExit:
		status = exit.Status
	}
	if err != ErrUsage {
		printed, split := err, opts.SplitJoined && status != 2
		if isExit {
			printed, split = exit.Err, true
		}
		for _, e := range lines(printed, split) {
			fmt.Fprintf(cmd.ErrOrStderr(), "%s: %v\n", root.Name(), e)
		}
	}
	if status == 2 {
		fmt.Fprint(cmd.ErrOrStderr(), cmd.UsageString())
	}
	return status
}

// isUsage reports whether cobra failed cmd before running it with an error that bypasses the flag
// error function: a missing required flag, flags of a group set wrongly, or arguments a leaf's Args
// refuses. Every error of a command with subcommands is one: a flag before a subcommand's name
// parses as its own.
func isUsage(cmd *cobra.Command, err error) bool {
	if errors.Is(err, ErrUsage) {
		return false
	}
	return cmd.HasSubCommands() || cmd.ValidateRequiredFlags() != nil || cmd.ValidateFlagGroups() != nil ||
		cmd.ValidateArgs(cmd.Flags().Args()) != nil
}

// lines are the errors err joins with split, or err alone.
func lines(err error, split bool) []error {
	if j, ok := err.(interface{ Unwrap() []error }); ok && split {
		return j.Unwrap()
	}
	return []error{err}
}

// Enum is the value of a flag that takes one of allowed, which its usage calls a typ.
func Enum[T ~string](p *T, typ string, allowed ...T) pflag.Value {
	return &enum[T]{p, typ, allowed}
}

type enum[T ~string] struct {
	p       *T
	typ     string
	allowed []T
}

func (e *enum[T]) String() string { return string(*e.p) }
func (e *enum[T]) Type() string   { return e.typ }

func (e *enum[T]) Set(v string) error {
	if !slices.Contains(e.allowed, T(v)) {
		names := make([]string, len(e.allowed))
		for i, a := range e.allowed {
			names[i] = string(a)
		}
		return errors.New("want " + strs.Or(names))
	}
	*e.p = T(v)
	return nil
}

// DetailsAnnotation is the annotation of a command that holds the rest of its description, which
// the generated reference page shows after its Long and --help leaves out, so the help shows its
// usage and examples within a screen.
const DetailsAnnotation = "chalkos.dev/details"

// Details sets the rest of cmd's description, as DetailsAnnotation holds it, and returns cmd.
func Details(cmd *cobra.Command, details string) *cobra.Command {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[DetailsAnnotation] = details
	return cmd
}
