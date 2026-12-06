package client

import (
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/reason"
)

// ReasonOf is the first reason in err's tree, depth first, with its metadata: a reason.Detailed
// error's, as within chalkd before it answers, or that of the nodev1.ReasonDetail of a node's
// answer. It is the zero Reason without one.
func ReasonOf(err error) (reason.Reason, map[string]string) {
	for _, e := range tree(err) {
		if d, ok := e.(reason.Detailed); ok {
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
					return reason.Reason{Domain: rd.GetDomain(), Name: rd.GetReason()}, rd.GetMetadata()
				}
			}
		}
	}
	return reason.Reason{}, nil
}

// IsReason reports whether err's reason, as ReasonOf finds it, is r.
func IsReason(err error, r reason.Reason) bool {
	got, _ := ReasonOf(err)
	return !r.IsZero() && got == r
}

// NewReasonDetail is the error detail a node attaches for r with the metadata.
func NewReasonDetail(r reason.Reason, metadata map[string]string) (*connect.ErrorDetail, error) {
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
