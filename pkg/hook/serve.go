package hook

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
)

// maxRequest bounds the ProgramRequest a program reads.
const maxRequest = 4 << 20

// Exit statuses of a program that Serve runs: a failed or panicking hook, a call whose deadline
// passed before it started, and a request it cannot serve. The last is EX_USAGE, not 2, which Go
// exits with on a fatal error.
const (
	ExitFailed     = 1
	ExitLate       = 3
	ExitBadRequest = 64
)

// Serve answers the ProgramRequest on standard input with the handlers and exits: 0 once it wrote
// the ProgramResponse to standard output. It reads the request until standard input ends, so the
// caller closes it after writing. SIGTERM and an interrupt cancel the hook's context. The
// program's slog default logger writes JSON lines to standard error, which chalkd puts in the
// journal with the call's ID.
func Serve(handlers ...Handler) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	status := ServeIO(ctx, os.Stdin, os.Stdout, os.Stderr, handlers...)
	stop()
	os.Exit(status)
}

// ServeIO is Serve on the streams given, returning the exit status. It sets the process's slog
// default logger, and with it the log package's output, to write JSON lines to errOut.
func ServeIO(ctx context.Context, in io.Reader, out, errOut io.Writer, handlers ...Handler) (status int) {
	logger := slog.New(slog.NewJSONHandler(errOut, nil))
	slog.SetDefault(logger)
	fail := func(status int, format string, args ...any) int {
		fmt.Fprintf(errOut, format+"\n", args...)
		return status
	}
	defer func() {
		if r := recover(); r != nil {
			status = fail(ExitFailed, "panic: %v\n%s", r, debug.Stack())
		}
	}()
	names := make([]string, 0, len(handlers))
	for _, h := range handlers {
		names = append(names, h.Name())
	}
	slices.Sort(names)
	for i := 1; i < len(names); i++ {
		if names[i] == names[i-1] {
			return fail(ExitFailed, "two hooks are called %s", names[i])
		}
	}
	data, err := io.ReadAll(io.LimitReader(in, maxRequest+1))
	switch {
	case err != nil:
		return fail(ExitBadRequest, "read the request: %v", err)
	case len(data) > maxRequest:
		return fail(ExitBadRequest, "the request is larger than %d bytes", maxRequest)
	}
	var req hookv1.ProgramRequest
	// A program is built against its own pkg/hook: a newer chalkd's fields must not break it.
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, &req); err != nil {
		return fail(ExitBadRequest, "the request: %v", err)
	}
	if req.ApiVersion != APIVersion {
		return fail(ExitBadRequest, "the request is of %q; this program speaks %s", req.ApiVersion, APIVersion)
	}
	var resp *hookv1.ProgramResponse
	switch req.Method {
	case hookv1.ProgramRequest_METHOD_DESCRIBE:
		resp = &hookv1.ProgramResponse{Response: &hookv1.ProgramResponse_Description{Description: Describe(handlers...)}}
	case hookv1.ProgramRequest_METHOD_RUN:
		i := slices.IndexFunc(handlers, func(h Handler) bool { return h.Name() == req.GetRun().GetHook() })
		if i < 0 {
			return fail(ExitBadRequest, "no hook called %s; this program has: %s", req.GetRun().GetHook(), strings.Join(names, ", "))
		}
		var deadline time.Time
		if req.GetDeadline() != nil {
			deadline = req.GetDeadline().AsTime()
			if !time.Now().Before(deadline) {
				return fail(ExitLate, "the call's deadline %s passed before it started", deadline.Format(time.RFC3339))
			}
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, deadline)
			defer cancel()
		}
		r := req.GetRun()
		run, err := handlers[i].Run(ctx, Call{ID: req.CallId, Hook: r.Hook, Cluster: r.Cluster, Run: r.Run, Step: r.Step,
			Target: r.Target, Self: req.Self, Attempt: r.Attempt, Staged: r.Staged, Deadline: deadline, Peer: req.Peer, Log: logger}, r.Args)
		if err != nil {
			return fail(ExitFailed, "%v", err)
		}
		resp = &hookv1.ProgramResponse{Response: &hookv1.ProgramResponse_Run{Run: run}}
	default:
		return fail(ExitBadRequest, "the request names no method chalkos knows: %s", req.Method)
	}
	b, err := protojson.Marshal(resp)
	if err != nil {
		return fail(ExitFailed, "the response: %v", err)
	}
	if _, err := out.Write(append(b, '\n')); err != nil {
		return fail(ExitFailed, "write the response: %v", err)
	}
	return 0
}
