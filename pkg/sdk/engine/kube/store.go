package kube

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// RunStore is an engine.Store on a Cluster's status.run: the engine's record in status.run.record,
// a summary of it in the other fields, and a version in status.run.version that moves on with
// every save. Another writer of the Cluster's status, such as the controller's members, does not
// conflict with a save: only a record that moved on does.
type RunStore struct {
	// Client writes the Cluster's status; Reader reads the Cluster past any cache, such as a
	// manager's API reader.
	Client client.Client
	Reader client.Reader
	Key    client.ObjectKey
	// Target is saved as status.run.target with every record: what the controller planned the run
	// from. Empty for a writer that plans no target, as chalkctl.
	Target string
	// Redact, when set, rewrites each line of the record a reader of the status sees, and each
	// trail entry, as one that removes Secret values.
	Redact func(string) string
	// OnTrail hears each trail entry, redacted; nil drops them. The record keeps the last line and
	// how many there were.
	OnTrail func(engine.TrailEntry)
	// OnSave hears each record once it is saved, redacted.
	OnSave func(ctx context.Context, rec *engine.Record)
}

var _ engine.Store = (*RunStore)(nil)

// Load reads the record in status.run. It is the record as saved, redacted: a resume goes on with
// the redacted lines, and a Secret value that matches part of a line, such as the
// fencing token in Reason, changes that line too.
func (s *RunStore) Load(ctx context.Context) (*engine.Record, string, error) {
	var c v1.Cluster
	if err := s.Reader.Get(ctx, s.Key, &c); err != nil {
		return nil, "", fmt.Errorf("read the run record of Cluster %s: %w", s.Key, err)
	}
	return Record(c.Status.Run)
}

// Record is the engine's record status.run holds and its version; nil and "" without one.
func Record(run *v1.ClusterRun) (*engine.Record, string, error) {
	if run == nil || run.Record == nil {
		return nil, "", nil
	}
	var rec engine.Record
	if err := json.Unmarshal(run.Record.Raw, &rec); err != nil {
		return nil, "", fmt.Errorf("the run record in status.run: %w", err)
	}
	return &rec, strconv.FormatInt(run.Version, 10), nil
}

// Save writes rec into status.run unless the record there moved on from version, an error that
// wraps engine.ErrConflict then. It retries a conflict of another writer of the status.
func (s *RunStore) Save(ctx context.Context, rec *engine.Record, version string) (string, error) {
	red, err := s.redacted(rec)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(red)
	if err != nil {
		return "", err
	}
	var saved int64
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var c v1.Cluster
		if err := s.Reader.Get(ctx, s.Key, &c); err != nil {
			return err
		}
		current, next := "", int64(1)
		if run := c.Status.Run; run != nil {
			next = run.Version + 1
			if run.Record != nil {
				current = strconv.FormatInt(run.Version, 10)
			}
		}
		if current != version {
			return engine.ErrConflict
		}
		c.Status.Run, saved = Summary(red, raw, next, s.Target), next
		return s.Client.Status().Update(ctx, &c)
	})
	switch {
	case errors.Is(err, engine.ErrConflict):
		return "", fmt.Errorf("Cluster %s: %w", s.Key, engine.ErrConflict)
	case err != nil:
		return "", fmt.Errorf("save the run record of Cluster %s: %w", s.Key, err)
	}
	if s.OnSave != nil {
		s.OnSave(ctx, red)
	}
	return strconv.FormatInt(saved, 10), nil
}

// Trail hands the entry, redacted, to OnTrail.
func (s *RunStore) Trail(_ context.Context, e engine.TrailEntry) error {
	if s.OnTrail != nil {
		e.Line = s.redact(e.Line)
		s.OnTrail(e)
	}
	return nil
}

// Summary is status.run for the record rec, whose JSON is raw, at version, planned from target.
func Summary(rec *engine.Record, raw []byte, version int64, target string) *v1.ClusterRun {
	run := &v1.ClusterRun{
		ID: rec.ID, Kind: string(rec.Kind), Executor: cmp.Or(rec.Executor, rec.Fence.Executor),
		State: string(rec.State), Reason: rec.Reason, Target: target, Current: rec.Current,
		Last: rec.Trail.Last, Version: version, Record: &apiextensionsv1.JSON{Raw: raw},
	}
	if rec.Fence.Generation > 0 {
		run.Fence = rec.Fence.String()
	}
	if !rec.Started.IsZero() {
		t := metav1.NewTime(rec.Started)
		run.Started = &t
	}
	if !rec.Updated.IsZero() {
		t := metav1.NewTime(rec.Updated)
		run.Updated = &t
	}
	return run
}

func (s *RunStore) redact(line string) string {
	if s.Redact == nil {
		return line
	}
	return s.Redact(line)
}

// redacted is a copy of rec whose free text is redacted: its reason, trail line, what it left
// open, its health's reason and message, and the nodes' errors. It leaves alone what names nodes,
// versions, images and sources, which a resume matches against the cluster: a redacted one would
// send the resume elsewhere. The inputs are stored verbatim, since a resume replays them; Secret
// values reach a run through secret sources, not through flag values. rec stays as it is: the
// engine goes on with it.
func (s *RunStore) redacted(rec *engine.Record) (*engine.Record, error) {
	data, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	var out engine.Record
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	if s.Redact == nil {
		return &out, nil
	}
	for _, line := range []*string{&out.Reason, &out.Trail.Last, &out.Degraded} {
		*line = s.redact(*line)
	}
	for i := range out.Open {
		out.Open[i] = s.redact(out.Open[i])
	}
	if out.Health != nil {
		out.Health.Reason, out.Health.Message = s.redact(out.Health.Reason), s.redact(out.Health.Message)
	}
	for _, st := range out.Plan {
		for _, nr := range st.Nodes {
			if nr != nil {
				nr.Error = s.redact(nr.Error)
			}
		}
	}
	return &out, nil
}
