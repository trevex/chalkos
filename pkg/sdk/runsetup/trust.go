package runsetup

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// PushReport is what pushes of a trust bundle reached.
type PushReport struct {
	// Asked counts the nodes asked.
	Asked int
	// Pushed are the nodes that took the bundle.
	Pushed []string
	// Unreachable are the nodes that did not answer; they get the lists with their next delivery.
	Unreachable []string
	// Failed are the nodes that answered and refused the bundle, with why.
	Failed map[string]error
	// Closed counts the connections the nodes closed, by peer and by the node that closed them.
	Closed map[string]map[string]int
}

// Add adds the pushes of another cluster.
func (r *PushReport) Add(o PushReport) {
	r.Asked += o.Asked
	r.Pushed = append(r.Pushed, o.Pushed...)
	r.Unreachable = append(r.Unreachable, o.Unreachable...)
	for name, err := range o.Failed {
		if r.Failed == nil {
			r.Failed = map[string]error{}
		}
		r.Failed[name] = err
	}
	for peer, on := range o.Closed {
		for node, n := range on {
			r.close(peer, node, n)
		}
	}
}

func (r *PushReport) close(peer, node string, n int) {
	if r.Closed == nil {
		r.Closed = map[string]map[string]int{}
	}
	if r.Closed[peer] == nil {
		r.Closed[peer] = map[string]int{}
	}
	r.Closed[peer][node] += n
}

// closedConn reads a connection chalkd closed, as "cp2 (2 connections)".
var closedConn = regexp.MustCompile(`^(.*) \((\d+) connections?\)$`)

// PushTrust gives every node of names, of the cluster nodes reaches, the trust bundle of that
// cluster in the secrets with UpdateTrust, side by side, under the fence ctx carries, and reports
// who got it, who was unreachable, who refused it and which connections the nodes closed. A node
// that can't be reached gets the lists with its next delivery; the report's Refused names those
// that answered and did not take them.
func PushTrust(ctx context.Context, nodes flavor.Nodes, secrets clustersecrets.Secrets, names []string) (PushReport, error) {
	trust, err := sdk.TrustBundleOf(secrets, nodes.Cluster().Name())
	if err != nil {
		return PushReport{}, err
	}
	r := PushReport{Asked: len(names)}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Go(func() {
			var resp *nodev1.UpdateTrustResponse
			err := nodes.Call(ctx, name, func(conn *client.Conn) (err error) {
				resp, err = conn.UpdateTrust(ctx, &nodev1.UpdateTrustRequest{Trust: trust})
				return err
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				r.Pushed = append(r.Pushed, name)
				for _, c := range resp.GetClosed() {
					if m := closedConn.FindStringSubmatch(c); m != nil {
						n, _ := strconv.Atoi(m[2])
						r.close(m[1], name, n)
					}
				}
			case Unreachable(err):
				r.Unreachable = append(r.Unreachable, name)
			default:
				if r.Failed == nil {
					r.Failed = map[string]error{}
				}
				r.Failed[name] = err
			}
		})
	}
	wg.Wait()
	return r, nil
}

// Unreachable reports whether a call's error is that of a node that did not answer.
func Unreachable(err error) bool {
	if client.NotSent(err) {
		return true
	}
	switch connect.CodeOf(err) {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
		return true
	}
	return false
}

// Refused is the error of the nodes that answered but did not take the trust bundle, nil when
// none did: unlike a node that does not answer, such a node may refuse the bundle again with its
// next delivery, so the lists it holds are not known to follow.
func (r PushReport) Refused() error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(r.Failed)) {
		errs = append(errs, fmt.Errorf("the trust bundle was refused: %w", r.Failed[name]))
	}
	return errors.Join(errs...)
}

// Lines say what the pushes reached: how many nodes took the bundle and which did not answer, then
// one line per peer whose connections the nodes closed.
func (r PushReport) Lines() []string {
	line := fmt.Sprintf("pushed to %d of %s", len(r.Pushed), strs.Count(r.Asked, "node"))
	var missed []string
	for _, name := range slices.Sorted(slices.Values(r.Unreachable)) {
		missed = append(missed, name+": unreachable")
	}
	if len(missed) > 0 {
		line += fmt.Sprintf(" (%s; %s the lists with %s next delivery)", strings.Join(missed, ", "), pick(len(missed) == 1, "it gets", "they get"), pick(len(missed) == 1, "its", "their"))
	}
	lines := []string{line}
	for _, peer := range slices.Sorted(maps.Keys(r.Closed)) {
		total := 0
		for _, n := range r.Closed[peer] {
			total += n
		}
		lines = append(lines, fmt.Sprintf("chalkd closed %s authenticated as %s (on %s)", strs.Count(total, "connection"), peer, strings.Join(slices.Sorted(maps.Keys(r.Closed[peer])), ", ")))
	}
	return lines
}

// CatchUpTrust is the trust bundle a run gives the nodes that report an older trust generation
// than Secrets', as a node that missed a revocation's push. It is nil without Secrets, as with a
// client file, which holds no lists, while Secrets record a rotation, whose steps move each
// node's trust in their order, and when Secrets have no bundle for the cluster, as one of several
// clusters without fleet documents.
func (s *Setup) CatchUpTrust() *nodev1.TrustBundle {
	if s.Secrets == nil || s.Secrets.Rotating() {
		return nil
	}
	bundle, err := sdk.TrustBundleOf(*s.Secrets, deliver.SecretsCluster(s.Cluster, *s.Secrets))
	if err != nil {
		return nil
	}
	return bundle
}
