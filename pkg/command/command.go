// Package command runs a program of the image's store with bounded output, for command facts and
// the renderers and checks of outputs. A program can echo the config it reads, so a failure's
// error names the exit status alone and keeps what it wrote to standard error apart.
package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// MaxOutput is the most a program may print on standard output.
const MaxOutput = 1 << 20

// InStore tells whether path is clean and below /nix/store, so no .. leads out of the image's
// store once a sandbox joins it to where that store is on the node.
func InStore(path string) bool {
	return strings.HasPrefix(path, "/nix/store/") && path == filepath.Clean(path)
}

// maxStderr bounds what an Error keeps of a program's standard error.
const maxStderr = 4096

// Run runs argv with stdin and env added to the caller's environment, and returns its standard
// output, refusing more than limit bytes. A failed program is an Error holding the start of its
// standard error; Run returns its output too, since a renderer prints its refusals and then fails.
func Run(ctx context.Context, argv []string, stdin []byte, limit int, env ...string) ([]byte, error) {
	stderr := &capped{limit: maxStderr}
	out, err := RunTo(ctx, argv, stdin, limit, stderr, env...)
	if failed, ok := errors.AsType[*Error](err); ok {
		failed.Stderr = strings.TrimSpace(stderr.buf.String())
	}
	return out, err
}

// RunTo is Run with standard error written to stderr as the command writes it, uncapped; the
// Error of a failed command then holds no Stderr.
func RunTo(ctx context.Context, argv []string, stdin []byte, limit int, stderr io.Writer, env ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	cmd.Stdin = bytes.NewReader(stdin)
	out := &limited{limit: limit}
	cmd.Stdout = out
	cmd.Stderr = stderr
	err := cmd.Run()
	if out.over {
		return nil, fmt.Errorf("it printed more than %d bytes", limit)
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		status := fmt.Sprintf("exit %d", exit.ExitCode())
		if exit.ExitCode() < 0 {
			status = exit.String()
		}
		return out.buf.Bytes(), &Error{Status: status}
	}
	if err != nil {
		return nil, err
	}
	return out.buf.Bytes(), nil
}

// Error is a program that failed. Its error names the exit status alone: the program can echo
// what it reads on standard input, the config, so chalkd logs what it wrote to standard error to
// the journal instead of returning it.
type Error struct {
	// Status is "exit N", or the signal that ended the program.
	Status string
	Stderr string
}

func (e *Error) Error() string {
	return "the command failed (" + e.Status + "); see the node's journal"
}

// capped keeps the start of what a program writes to standard error, up to limit bytes.
type capped struct {
	buf   bytes.Buffer
	limit int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.limit - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// limited keeps what a program prints up to limit bytes and notes when it prints more.
type limited struct {
	buf   bytes.Buffer
	limit int
	over  bool
}

func (l *limited) Write(p []byte) (int, error) {
	if l.buf.Len()+len(p) > l.limit {
		l.over = true
		return 0, errors.New("output limit reached")
	}
	return l.buf.Write(p)
}
