package chalkctl

import (
	"context"
	"fmt"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// handedOver reports whether rec says the chalkos controller runs the cluster now.
func handedOver(rec *engine.Record) bool {
	return rec != nil && rec.Handover != nil && rec.Handover.To != ""
}

// handoverTime is when a handover happened, in the local time zone, for messages.
func handoverTime(h *engine.Handover) string { return h.At.Local().Format("2006-01-02 15:04") }

// checkHandover refuses rec's cluster when the controller runs it, unless f takes it over, which
// it says on standard error.
func (a *app) checkHandover(rec *engine.Record, cluster string, f flavor.NodeFlags) error {
	if !handedOver(rec) {
		return nil
	}
	if !f.TakeOver {
		return fmt.Errorf("cluster %s is run by the chalkos controller at %s since %s (chalkctl cluster import). Change its objects there, or bring it back with chalkctl cluster export. To act anyway, as when that cluster is down, pass --take-over",
			cluster, rec.Handover.To, handoverTime(rec.Handover))
	}
	fmt.Fprintf(a.stderr, "chalkctl: --take-over: running cluster %s although the chalkos controller at %s runs it; the controller is not told, so pause its Cluster first when its API server answers\n", cluster, rec.Handover.To)
	return nil
}

// warnHandover says on standard error, once per command, that the controller runs the cluster,
// for a command that reads it.
func (a *app) warnHandover(f flavor.NodeFlags, cluster string) {
	rec, _, err := a.readRecord(f, cluster)
	if err != nil || !handedOver(rec) || f.TakeOver || !a.warnedFiles.first("handover "+cluster) {
		return
	}
	fmt.Fprintf(a.stderr, "chalkctl: warning: cluster %s is run by the chalkos controller at %s; these files and the secrets file are a copy as of the import\n", cluster, rec.Handover.To)
}

// handoverChecked is store, or the refusal of its cluster, which closes it.
func (a *app) handoverChecked(store *engine.FileStore, f flavor.NodeFlags, cluster string) (*engine.FileStore, error) {
	rec, _, err := store.Load(context.Background())
	if err == nil {
		err = a.checkHandover(rec, cluster, f)
	}
	if err != nil {
		store.Close()
		return nil, err
	}
	return store, nil
}

// describeHandover prints the line of runs describe that says who runs the cluster since a
// handover; nothing without one.
func (a *app) describeHandover(h *engine.Handover) {
	switch {
	case h == nil:
	case h.To != "":
		fmt.Fprintf(a.stdout, "handover: the chalkos controller at %s runs the cluster since %s\n", h.To, handoverTime(h))
	case h.From != "":
		fmt.Fprintf(a.stdout, "handover: chalkctl runs the cluster again since %s, back from %s\n", handoverTime(h), h.From)
	}
}
