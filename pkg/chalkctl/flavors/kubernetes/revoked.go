package kubernetes

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/strs"
)

var _ flavor.RevocationAdvice = (*Plugin)(nil)

// RevocationError words the SDK flavor's revocation errors with chalkctl node unrevoke, chalkctl
// node revoke --refresh and --ignore-revoked.
func (*Plugin) RevocationError(err error) error {
	if r, ok := errors.AsType[*sdkflavor.RevokedError](err); ok {
		return fmt.Errorf("%s is revoked %s, and %s only once chalkctl node unrevoke %s lets it back in, or with --ignore-revoked", r.Node, sdkflavor.RevokedSince(r.Since), r.Does, r.Node)
	}
	if u, ok := errors.AsType[*sdkflavor.UnknownRevokedError](err); ok {
		return fmt.Errorf("%w; %s only once one does, or with --ignore-revoked", u.Err, u.Does)
	}
	if nr, ok := errors.AsType[*sdkflavor.NotRefreshedError](err); ok {
		var errs []error
		if len(nr.Unknown) > 0 {
			errs = append(errs, unknownRevoked(nr.Unknown, nr.UnknownErr))
		}
		if len(nr.Failed) > 0 {
			errs = append(errs, notRefreshedError(nr.Failed))
		}
		return errors.Join(errs...)
	}
	return err
}

// RefreshedLine says what the SDK flavor's Refresh did to the node's revocation, and names
// chalkctl node unrevoke for a node it revoked again.
func (*Plugin) RefreshedLine(r sdkflavor.Refreshed) string {
	if r.Again {
		return fmt.Sprintf("revoked node %s again (%s): it was handed certificates while revoked, then dropped from the revoked nodes, pruned or unrevoked; if it was unrevoked deliberately, run chalkctl node unrevoke %s with the secrets file",
			r.Node, sdkflavor.RevokedSince(r.Since), r.Node)
	}
	return refreshedLine(r.Node, r.Since)
}

// refreshedLine says that the node's revocation was refreshed, with its new time.
func refreshedLine(node string, since time.Time) string {
	return fmt.Sprintf("refreshed the revocation of %s: revoked %s", node, sdkflavor.RevokedSince(since))
}

// UnrefreshedError says how to let the node in while its revocation is recorded as not refreshed.
func (*Plugin) UnrefreshedError(node, does string) error {
	return fmt.Errorf("the secrets file records the revocation of %s as not refreshed, so the revoked nodes may have dropped it by its expiry; "+
		"%s only once %s lists it again and clears the record, or chalkctl node unrevoke %s with the secrets file lets it back in, or with --ignore-revoked",
		node, does, refreshCommand(node), node)
}

// notRefreshedError is the error of a refresh that failed for the revoked nodes, each for why.
func notRefreshedError(failed []sdkflavor.RefreshFailure) error {
	if len(failed) == 1 {
		return fmt.Errorf("the revocation of %s, which was handed certificates while revoked, was not refreshed (%v); pruning may drop it from the revoked nodes while they are valid, so refresh it with %s",
			failed[0].Node, failed[0].Err, refreshCommand(failed[0].Node))
	}
	var nodes, why []string
	for _, f := range failed {
		nodes, why = append(nodes, f.Node), append(why, f.Err.Error())
	}
	return fmt.Errorf("the revocations of %s, which were handed certificates while revoked, were not refreshed (%s); pruning may drop them from the revoked nodes while those are valid, so refresh each with %s",
		strs.And(nodes), strings.Join(why, "; "), refreshCommand("<node>"))
}

// unknownRevoked is the error of a refresh of the names' revocations while no control plane says
// which nodes are revoked.
func unknownRevoked(names []string, err error) error {
	if len(names) == 1 {
		return fmt.Errorf("%w; whether %s is revoked is unknown, so its revocation was not refreshed after it was handed certificates: if it is revoked, pruning may drop it from the revoked nodes while they are valid, so once a control plane answers, refresh it with %s",
			err, names[0], refreshCommand(names[0]))
	}
	return fmt.Errorf("%w; which of %s are revoked is unknown, so no revocation was refreshed after they were handed certificates: pruning may drop a revoked one from the revoked nodes while those are valid, so once a control plane answers, refresh each revoked one with %s",
		err, strs.And(names), refreshCommand("<node>"))
}

// refreshCommand is the command that refreshes the revocation of node.
func refreshCommand(node string) string {
	return "chalkctl node revoke " + node + " --refresh"
}
