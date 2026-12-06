package chalkctl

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
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// pushReport is what pushes of a trust bundle reached: the nodes asked, those that took it, those
// that did not answer and those that refused it, and the connections the nodes closed, by peer and
// by the node that closed them.
type pushReport struct {
	asked       int
	pushed      []string
	unreachable []string
	failed      map[string]error
	closed      map[string]map[string]int
}

// add adds the pushes of another cluster.
func (r *pushReport) add(o pushReport) {
	r.asked += o.asked
	r.pushed = append(r.pushed, o.pushed...)
	r.unreachable = append(r.unreachable, o.unreachable...)
	for name, err := range o.failed {
		if r.failed == nil {
			r.failed = map[string]error{}
		}
		r.failed[name] = err
	}
	for peer, on := range o.closed {
		for node, n := range on {
			r.close(peer, node, n)
		}
	}
}

func (r *pushReport) close(peer, node string, n int) {
	if r.closed == nil {
		r.closed = map[string]map[string]int{}
	}
	if r.closed[peer] == nil {
		r.closed[peer] = map[string]int{}
	}
	r.closed[peer][node] += n
}

// closedConn reads a connection chalkd closed, as "cp2 (2 connections)".
var closedConn = regexp.MustCompile(`^(.*) \((\d+) connections?\)$`)

// pushTrust gives every node of names, of the cluster s reaches, the cluster's trust bundle of the
// secrets with UpdateTrust, side by side, under the fence ctx carries, and reports who got it, who
// was unreachable, who refused it and which connections the nodes closed. A node that can't be
// reached gets the lists with its next delivery; the report's refused names those that answered
// and did not take them.
func (a *app) pushTrust(ctx context.Context, s nodeSet, secrets clustersecrets.Secrets, names []string) (pushReport, error) {
	trust, err := sdk.TrustBundleOf(secrets, s.cluster.name)
	if err != nil {
		return pushReport{}, err
	}
	r := pushReport{asked: len(names)}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Go(func() {
			var resp *nodev1.UpdateTrustResponse
			err := s.Call(ctx, name, func(conn *client.Conn) (err error) {
				resp, err = conn.UpdateTrust(ctx, &nodev1.UpdateTrustRequest{Trust: trust})
				return err
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				r.pushed = append(r.pushed, name)
				for _, c := range resp.GetClosed() {
					if m := closedConn.FindStringSubmatch(c); m != nil {
						n, _ := strconv.Atoi(m[2])
						r.close(m[1], name, n)
					}
				}
			case unreachable(err):
				r.unreachable = append(r.unreachable, name)
			default:
				if r.failed == nil {
					r.failed = map[string]error{}
				}
				r.failed[name] = err
			}
		})
	}
	wg.Wait()
	return r, nil
}

// unreachable reports whether a call's error is that of a node that did not answer.
func unreachable(err error) bool {
	if client.NotSent(err) {
		return true
	}
	switch connect.CodeOf(err) {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
		return true
	}
	return false
}

// refused is the error of the nodes that answered but did not take the trust bundle, nil when
// none did: unlike a node that does not answer, such a node may refuse the bundle again with its
// next delivery, so the lists it holds are not known to follow.
func (r pushReport) refused() error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(r.failed)) {
		errs = append(errs, fmt.Errorf("the trust bundle was refused: %w", r.failed[name]))
	}
	return errors.Join(errs...)
}

// say prints what the pushes reached.
func (r pushReport) say(a *app) {
	line := fmt.Sprintf("pushed to %d of %s", len(r.pushed), strs.Count(r.asked, "node"))
	var missed []string
	for _, name := range slices.Sorted(slices.Values(r.unreachable)) {
		missed = append(missed, name+": unreachable")
	}
	if len(missed) > 0 {
		line += fmt.Sprintf(" (%s; %s the lists with %s next delivery)", strings.Join(missed, ", "), pick(len(missed) == 1, "it gets", "they get"), pick(len(missed) == 1, "its", "their"))
	}
	fmt.Fprintln(a.stdout, line)
	for _, peer := range slices.Sorted(maps.Keys(r.closed)) {
		total := 0
		for _, n := range r.closed[peer] {
			total += n
		}
		fmt.Fprintf(a.stdout, "chalkd closed %s authenticated as %s (on %s)\n", strs.Count(total, "connection"), peer, strings.Join(slices.Sorted(maps.Keys(r.closed[peer])), ", "))
	}
}

// pick is yes when cond holds, else no.
func pick(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}
