// Package reason names why a node refused a request as a (domain, name) pair. chalkd attaches it
// to the error as a nodev1.ReasonDetail; a client matches on the pair, never on the message.
// chalkos.dev holds the node's own reasons, a flavor's API group the flavor's, and a kind's API
// group the reasons of its change rules.
package reason

import (
	"fmt"
	"regexp"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
)

// Core is the domain of the node's own reasons.
const Core = "chalkos.dev"

// ConfigRefusedKey is the metadata key every refusal by an image's own checks carries, with the
// value "true", whatever its reason.
const ConfigRefusedKey = "configRefused"

// Reason is why a node refused: a domain and a name in UPPER_SNAKE_CASE, unique within it.
type Reason struct{ Domain, Name string }

// The node's own reasons.
var (
	// TrialRecordUnreadable: the record of the config's trial cannot be read; the node refuses
	// other changes until RollbackConfig restores the previous config.
	TrialRecordUnreadable = Reason{Core, "TRIAL_RECORD_UNREADABLE"}
	// ConfigRefused: the image refused the config itself, until the config or the image changes.
	ConfigRefused = Reason{Core, "CONFIG_REFUSED"}
	// InstalledAndReboots: the node accepted an install and reboots into it.
	InstalledAndReboots = Reason{Core, "INSTALLED_AND_REBOOTS"}
)

// String is domain/NAME, such as kubernetes.chalkos.dev/REVOKED_LIST_FULL; NAME alone without a
// domain; empty for the zero Reason.
func (r Reason) String() string {
	switch {
	case r.Name == "":
		return ""
	case r.Domain == "":
		return r.Name
	}
	return r.Domain + "/" + r.Name
}

// IsZero reports whether r is no reason.
func (r Reason) IsZero() bool { return r == Reason{} }

// shape is NAME or domain/NAME.
var shape = regexp.MustCompile(`^(?:([a-z0-9.-]+)/)?([A-Z][A-Z0-9_]*)$`)

// Parse reads NAME or domain/NAME, as a change rule names its reason. A bare NAME has no Domain;
// the caller supplies the one it stands in.
func Parse(s string) (Reason, error) {
	m := shape.FindStringSubmatch(s)
	if m == nil {
		return Reason{}, fmt.Errorf("%q is no reason: write NAME or domain/NAME, NAME in UPPER_SNAKE_CASE", s)
	}
	return Reason{Domain: m[1], Name: m[2]}, nil
}

// Detailed is an error that gives its reason, and metadata a client may print or act on, before
// chalkd answers with it, such as an error of rpc.Reasonf or a *check.Refusal.
type Detailed interface {
	ReasonDetail() (Reason, map[string]string)
}

// Of is the first reason in err's tree, depth first: a Detailed error's, or that of the
// nodev1.ReasonDetail of a node's answer, with its metadata. It is the zero Reason without one.
func Of(err error) (Reason, map[string]string) {
	for _, e := range tree(err) {
		if d, ok := e.(Detailed); ok {
			if r, md := d.ReasonDetail(); !r.IsZero() {
				return r, md
			}
		}
		ds, ok := e.(interface{ Details() []*connect.ErrorDetail })
		if !ok {
			continue
		}
		for _, detail := range ds.Details() {
			if v, err := connectproto.UnmarshalErrorDetail(detail); err == nil {
				if rd, ok := v.(*nodev1.ReasonDetail); ok {
					return Reason{Domain: rd.GetDomain(), Name: rd.GetReason()}, rd.GetMetadata()
				}
			}
		}
	}
	return Reason{}, nil
}

// Is reports whether err's reason, as Of finds it, is r.
func Is(err error, r Reason) bool {
	got, _ := Of(err)
	return !r.IsZero() && got == r
}

// Detail is the error detail chalkd attaches for r with the metadata.
func Detail(r Reason, metadata map[string]string) (*connect.ErrorDetail, error) {
	return connectproto.NewErrorDetail(&nodev1.ReasonDetail{Domain: r.Domain, Reason: r.Name, Metadata: metadata})
}

// tree is err and the errors it wraps, depth first.
func tree(err error) []error {
	if err == nil {
		return nil
	}
	all := []error{err}
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		all = append(all, tree(u.Unwrap())...)
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			all = append(all, tree(e)...)
		}
	}
	return all
}
