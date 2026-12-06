package rpc

import (
	"errors"
	"fmt"
	"io/fs"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/reason"
)

type domainError struct{ error }

func TestCodes(t *testing.T) {
	codes := Codes{CodeFor[domainError](connect.CodeFailedPrecondition)}
	refused := Errorf(connect.CodeInvalidArgument, "the request names no image")
	for name, tc := range map[string]struct {
		err  error
		want connect.Code
	}{
		"no error":             {nil, 0},
		"no code":              {fs.ErrNotExist, connect.CodeInternal},
		"a code":               {refused, connect.CodeInvalidArgument},
		"a wrapped code":       {fmt.Errorf("upgrade: %w", refused), connect.CodeInvalidArgument},
		"the outermost code":   {Errorf(connect.CodeInternal, "the image's facts: %w", refused), connect.CodeInternal},
		"a connect error":      {fmt.Errorf("ask: %w", connect.NewError(connect.CodeUnavailable, fs.ErrNotExist.Error()).WithCause(fs.ErrNotExist)), connect.CodeUnavailable},
		"a domain error":       {fmt.Errorf("activate: %w", domainError{fs.ErrNotExist}), connect.CodeFailedPrecondition},
		"a code in a join":     {errors.Join(fs.ErrNotExist, refused), connect.CodeInvalidArgument},
		"a domain error first": {fmt.Errorf("%w: %w", domainError{fs.ErrNotExist}, refused), connect.CodeFailedPrecondition},
	} {
		if got := codes.Of(tc.err); got != tc.want {
			t.Errorf("%s: Of(%v) = %v, want %v", name, tc.err, got, tc.want)
		}
	}
}

// Error answers with the whole text and the code, keeps a connect error as it is and carries the
// details of the error in its tree that has its code.
func TestCodesError(t *testing.T) {
	ce := Codes(nil).Error(fmt.Errorf("upgrade: %w", Errorf(connect.CodeInvalidArgument, "no image")))
	if ce.Code() != connect.CodeInvalidArgument || ce.Message() != "upgrade: no image" {
		t.Errorf("Error() = %v", ce)
	}
	direct := connect.NewError(connect.CodeUnimplemented, "not served")
	if got := Codes(nil).Error(direct); got != direct {
		t.Errorf("Error(%v) = %v, want it as it is", direct, got)
	}
	detail, err := connectproto.NewErrorDetail(wrapperspb.String("ask another"))
	if err != nil {
		t.Fatal(err)
	}
	notMember := detailedError{detail}
	for name, tc := range map[string]struct {
		err     error
		code    connect.Code
		details int
	}{
		"a detailed error":         {fmt.Errorf("remove: %w", notMember), connect.CodeFailedPrecondition, 1},
		"the same code outside":    {Errorf(connect.CodeFailedPrecondition, "remove: %w", notMember), connect.CodeFailedPrecondition, 1},
		"another code outside":     {Errorf(connect.CodeUnavailable, "remove: %w", notMember), connect.CodeUnavailable, 0},
		"a detailed error in join": {errors.Join(fs.ErrNotExist, notMember), connect.CodeFailedPrecondition, 1},
	} {
		got := Codes(nil).Error(tc.err)
		if got.Code() != tc.code || len(got.Details()) != tc.details || got.Message() != tc.err.Error() {
			t.Errorf("%s: Error() = %v with %d details, want %v with %d", name, got, len(got.Details()), tc.code, tc.details)
		}
	}
}

// detailedError fails a precondition and tells the client what to do with a detail.
type detailedError struct{ detail *connect.ErrorDetail }

func (detailedError) Error() string { return "not a member" }

func (detailedError) Code() connect.Code { return connect.CodeFailedPrecondition }

func (e detailedError) Details() []*connect.ErrorDetail { return []*connect.ErrorDetail{e.detail} }

// A reason and its metadata travel with the error to the client, also from a reason-giving error
// wrapped below an error of another code, and survive the client's reading.
func TestErrorCarriesTheReason(t *testing.T) {
	trial := reason.TrialRecordUnreadable
	for name, err := range map[string]error{
		"Reasonf":        Reasonf(connect.CodeFailedPrecondition, trial, "read the record"),
		"ConfigRefusedf": ConfigRefusedf(connect.CodeFailedPrecondition, trial, "read the record"),
		"wrapped":        Errorf(connect.CodeInvalidArgument, "deliver: %w", ConfigRefusedf(connect.CodeFailedPrecondition, trial, "read the record")),
	} {
		ce := Codes(nil).Error(err)
		got, gotMD := client.ReasonOf(ce)
		if got != trial {
			t.Errorf("%s: reason %v, want %v", name, got, trial)
		}
		if reason.IsConfigRefused(gotMD) != (name != "Reasonf") {
			t.Errorf("%s: metadata %v", name, gotMD)
		}
		// The client gets the details alone, without the error they came from.
		remote := withDetails(connect.NewError(ce.Code(), ce.Message()), ce.Details())
		if r, rmd := client.ReasonOf(remote); r != trial || reason.IsConfigRefused(rmd) != (name != "Reasonf") {
			t.Errorf("%s: the details alone give %v, %v", name, r, rmd)
		}
	}
	if r, _ := client.ReasonOf(Codes(nil).Error(Errorf(connect.CodeInternal, "no reason"))); !r.IsZero() {
		t.Errorf("an error without a reason gives %v", r)
	}
}

// ReasonWith carries its metadata to the client with the reason.
func TestReasonWithCarriesMetadata(t *testing.T) {
	md := map[string]string{"fence": "lab/42", "accepted": "lab/43"}
	ce := Codes(nil).Error(ReasonWith(connect.CodeFailedPrecondition, reason.StaleFence, md, "fence %s is old", "lab/42"))
	got, gotMD := client.ReasonOf(withDetails(connect.NewError(ce.Code(), ce.Message()), ce.Details()))
	if got != reason.StaleFence || gotMD["fence"] != "lab/42" || gotMD["accepted"] != "lab/43" || ce.Message() != "fence lab/42 is old" {
		t.Errorf("got %v %v %q", got, gotMD, ce.Message())
	}
}
