package runsetup

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// Output is where run setup says what it found. Say says a line of progress; Note says something
// an operator should know that is no warning, as a fence that could not be read; Warn warns. Each
// is optional: a nil callback drops what it would have said.
type Output struct {
	Say, Note, Warn func(format string, args ...any)
}

func (o Output) say(format string, args ...any) {
	if o.Say != nil {
		o.Say(format, args...)
	}
}

func (o Output) note(format string, args ...any) {
	if o.Note != nil {
		o.Note(format, args...)
	}
}

func (o Output) warn(format string, args ...any) {
	if o.Warn != nil {
		o.Warn(format, args...)
	}
}

// Setup is what a run on a cluster's nodes is set up with: the nodes it reaches, the fleet
// documents' cluster, the secrets store it delivers from and who runs it.
type Setup struct {
	Nodes   flavor.Nodes
	Cluster *deliver.Cluster
	// Secrets is the cluster's secrets store, nil with credentials that hold none, as a client
	// file; SecretsName names it in the refusal of a stale one.
	Secrets     *clustersecrets.Secrets
	SecretsName string
	// ClearPending drops names from the cluster's pending revocations in the secrets store, once
	// RunPending ran them. It reads the store again for its write and retries the write when
	// another writer changed the store since: a rotation or revocation of another cluster may
	// write it meanwhile. Clearing a name that is no longer pending does nothing. It may update
	// Secrets to what it wrote; RunPending does not read Secrets again. ctx is the run's, which
	// carries its token and may be cancelled once the revocations ran: ClearPending should write
	// regardless, as with context.WithoutCancel, or the revocations run again with the next
	// command. When ClearPending is nil, or fails, RunPending warns that the store still records
	// the revocations that succeeded.
	ClearPending func(ctx context.Context, names []string) error
	// Executor names the run on the nodes, as engine.Engine's does.
	Executor string
	Output   Output
}

// TakeRequest is the request of a token above the fences of the nodes read, raising the nodes
// raise, refused while a node holds a newer trust generation than Secrets'.
func (s *Setup) TakeRequest(read, raise []string) engine.TakeRequest {
	r := engine.TakeRequest{Cluster: s.Cluster.Name(), Executor: s.Executor, Read: read, Raise: raise}
	if s.Secrets != nil {
		r.TrustGeneration, r.Secrets = s.Secrets.TrustGeneration, s.SecretsName
	}
	return r
}

// Fence takes the cluster's next token in store, as engine.Take does with TakeRequest, says which
// nodes' fences it could not read or another executor raised, and returns ctx carrying it. A
// caller that needs more of the request calls TakeRequest, amends the value and calls engine.Take
// itself, then Report: a revocation, for one, adds the catch-up Trust.
func (s *Setup) Fence(ctx context.Context, store engine.Store, read, raise []string) (context.Context, engine.Taken, error) {
	ctx, taken, err := engine.Take(ctx, store, s.Nodes, s.TakeRequest(read, raise))
	if err != nil {
		return ctx, taken, err
	}
	s.reportFences(taken)
	return ctx, taken, nil
}

// Report says what taking a token found: the nodes whose fence it could not read for another
// reason than not answering, whose first call may then refuse the token; the nodes whose fence
// another executor raised, one line per token; and the nodes it gave the trust bundle of
// generation, which they lacked.
func (s *Setup) Report(taken engine.Taken, generation uint64) {
	s.reportFences(taken)
	if n := len(taken.TrustUpdated); n > 0 {
		s.Output.say("%s %s trust generation %d, which %s lacked", strs.And(taken.TrustUpdated), pick(n == 1, "gets", "get"), generation, pick(n == 1, "it", "they"))
	}
}

// reportFences is Report's part about fences.
func (s *Setup) reportFences(taken engine.Taken) {
	for _, name := range slices.Sorted(maps.Keys(taken.Unread)) {
		s.Output.note("could not read the fence of %s, so the token may not exceed it: %v", name, taken.Unread[name])
	}
	by := map[string][]engine.Observed{}
	for _, o := range taken.Newer {
		key := engine.RecordFence{Cluster: o.Fence.GetCluster(), Generation: o.Fence.GetGeneration()}.String()
		by[key] = append(by[key], o)
	}
	for _, token := range slices.Sorted(maps.Keys(by)) {
		var names []string
		for _, o := range by[token] {
			names = append(names, o.Node)
		}
		f := by[token][0].Fence
		s.Output.note("%s accepted fence %s from %s at %s; this run takes %s",
			strs.And(names), token, cmp.Or(f.GetExecutor(), "an unnamed executor"), f.GetAccepted().AsTime().UTC().Format(time.TimeOnly), taken.Fence)
	}
}

// Started says what starting or resuming a run found, as Report does, and runs the cluster's
// pending revocations under the token ctx carries.
func (s *Setup) Started(ctx context.Context, taken engine.Taken, generation uint64) {
	s.Report(taken, generation)
	s.RunPending(ctx)
}

// pick is yes when cond holds, else no.
func pick(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}
