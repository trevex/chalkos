// Package flavor is what a flavor declares once for every program: the SDK, chalkctl, chalkd and
// the console find its optional parts by type assertion on a Flavor, and each program's adapter
// package adds only what needs that program's runtime: chalkd's Node, chalkctl's commands and
// terminal, the console's TUI. It imports low-level packages alone, so pkg/sdk, pkg/sdk/rotation
// and every flavor's own packages import it.
package flavor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/outputs"
	"github.com/trevex/chalkos/pkg/schema"
)

// Flavor is a flavor's part shared by every program.
type Flavor interface {
	// Name is the flavor, as /etc/chalkos/flavor and a node's Info name it.
	Name() string
}

// Set is the flavors a program knows; the zero Set serves plain images.
type Set []Flavor

// Check refuses two flavors of one name.
func (s Set) Check() error {
	seen := map[string]bool{}
	for _, f := range s {
		if seen[f.Name()] {
			return fmt.Errorf("two flavors are called %s", f.Name())
		}
		seen[f.Name()] = true
	}
	return nil
}

// Hooks are the flavors of s that implement the part T, in the set's order.
func Hooks[T any](s Set) []T {
	var list []T
	for _, f := range s {
		if h, ok := f.(T); ok {
			list = append(list, h)
		}
	}
	return list
}

// NodeDocuments are the documents a node gets of docs, after every flavor's Documents filter.
func (s Set) NodeDocuments(docs []config.Document) []config.Document {
	for _, d := range Hooks[Documents](s) {
		docs = d.NodeDocuments(docs)
	}
	return docs
}

// Payloads are the payloads every flavor issues the node of the cluster with the documents, from
// the cluster's part of the secrets at now.
func (s Set) Payloads(sec clustersecrets.Secrets, cluster, node string, docs []config.Document, now time.Time) ([]*anypb.Any, error) {
	var payloads []*anypb.Any
	for _, p := range Hooks[Payloads](s) {
		got, err := p.Payloads(sec, cluster, node, docs, now)
		if err != nil {
			return nil, err
		}
		payloads = append(payloads, got...)
	}
	return payloads, nil
}

// ContractFacts are the facts of the flavor of an image's contract, whose files read reads by their
// names in the image's directory; nil for an image whose flavor has none. An image carries one
// flavor, so the facts of two are refused.
func (s Set) ContractFacts(read func(name string) ([]byte, error)) (*anypb.Any, error) {
	var facts *anypb.Any
	var first Flavor
	for _, f := range s {
		p, ok := f.(ImageFacts)
		if !ok {
			continue
		}
		got, err := p.ContractFacts(read)
		if err != nil {
			return nil, err
		}
		if got == nil {
			continue
		}
		if facts != nil {
			return nil, fmt.Errorf("the image's contract carries facts of the %s and %s flavors", first.Name(), f.Name())
		}
		facts, first = got, f
	}
	return facts, nil
}

// Target adds to t the translation of an image with the facts, which are not nil, by the first
// flavor that claims them; claimed is false when none does.
func (s Set) Target(facts *anypb.Any, t *config.Target) (claimed bool, err error) {
	for _, p := range Hooks[ImageFacts](s) {
		if claimed, err = p.Target(facts, t); claimed || err != nil {
			return claimed, err
		}
	}
	return false, nil
}

// ImageFacts is a flavor whose images carry facts config is translated with.
type ImageFacts interface {
	// ContractFacts reads the facts of an image's contract: read takes a file name within the
	// image's directory, as its contract layer holds it. They are nil for an image without them.
	ContractFacts(read func(name string) ([]byte, error)) (*anypb.Any, error)
	// Target adds to t's translators the flavor's translation of an image with the facts; claimed
	// is false for facts of another flavor.
	Target(facts *anypb.Any, t *config.Target) (claimed bool, err error)
}

// Validators is a flavor that links the Go code of its images' validator programs, which run
// in-process wherever config is checked against a node's image, so config is refused before it
// reaches the node. The image runs its own programs again, which decide.
type Validators interface {
	// Validators are the flavor's validators that an image of the schemas runs, by the names the
	// image gives them; none for an image without the flavor's kinds.
	Validators(s *schema.Schemas) []outputs.LinkedValidator
}

// Documents is a flavor that filters the documents a node gets.
type Documents interface {
	// NodeDocuments are the documents of a node's files that the node gets: docs or a new slice,
	// with no document changed.
	NodeDocuments(docs []config.Document) []config.Document
}

// Payloads is a flavor that issues a node payloads from its cluster's part of the secrets, such as
// the Kubernetes share.
type Payloads interface {
	// Payloads are the flavor's payloads for the node of the cluster with the documents, issued
	// from the cluster's part of the secrets at now; none for a node the flavor gives nothing.
	Payloads(s clustersecrets.Secrets, cluster, node string, docs []config.Document, now time.Time) ([]*anypb.Any, error)
}

// Expiry is when a CA of the secrets expires and from when it is reported as expiring, with the
// rotation that replaces it.
type Expiry struct {
	// Name is the CA's, as a node's status names it, such as "OS CA".
	Name string
	// Kind is the rotation that replaces the CA.
	Kind clustersecrets.RotationKind
	// NotAfter is when the CA's certificate expires.
	NotAfter time.Time
	// WarnAt is when chalkd starts reporting the CA as expiring: a year before NotAfter, 18
	// months for the node CA.
	WarnAt time.Time
}

// Expiring reports whether the CA is reported as expiring at now: after WarnAt, as chalkd
// reports a CA with less than the warning window left.
func (e Expiry) Expiring(now time.Time) bool { return now.After(e.WarnAt) }

// CAs is a flavor whose CAs a cluster's part of the secrets holds, as the Kubernetes CAs.
type CAs interface {
	// CAs are when the flavor's CAs of the cluster's part of the secrets expire.
	CAs(s clustersecrets.Secrets, cluster string) ([]Expiry, error)
}

// Status reads the flavor's part of a node's status; the programs' adapters write it.
type Status interface {
	// ReadStatus reads the flavor's part of the status of the node conn reaches, whose image
	// carries the flavor.
	ReadStatus(ctx context.Context, conn *client.Conn) (Section, error)
}

// Section is a flavor's part of a node's status.
type Section struct {
	// Message is the flavor's status as its service answers it; status -o json prints it under
	// the flavor's name.
	Message proto.Message
	// Problems are what the section shows wrong, each in a few words, which status summaries and
	// the console count.
	Problems []string
}

// Roles is a flavor whose nodes take parts in its cluster that change how a rollout treats
// them.
type Roles interface {
	// DeclaredRole reads the node's part from the cluster's documents: its Names and whether it is
	// a Coordinator. It does not know whether the node serves the cluster yet, so Member and Held
	// stay unset.
	DeclaredRole(c Cluster, node string) (Role, error)
	// ObservedRole asks the node conn reaches for its part.
	ObservedRole(ctx context.Context, conn *client.Conn) (Role, error)
}

// Role is a node's part in its flavor's cluster.
type Role struct {
	// Names are the flavor's names of the part, such as "controlplane".
	Names []string
	// Coordinator is set for a node that acts for the others; coordinators go first, one at a
	// time.
	Coordinator bool
	// Member is set for a node that serves the cluster, which a rollout releases only once it does
	// again, and which stays held after it fell back.
	Member bool
	// Held completes "it stays" for a held member, such as "cordoned".
	Held string
}

// Revocation is a flavor that lists revoked nodes: it refuses to hand them what the secrets
// issue, refreshes their revocations once a command handed them something anyway, says which
// nodes hold the node CA, and prunes the list after a rotation.
type Revocation interface {
	// Revoked reads through nodes which of names the flavor lists as revoked, as Revoked with
	// Listed and Since set. With install, names are nodes about to be installed, which are not
	// asked; a name whose list can be read only once its node is installed comes back with Later
	// set. The error says why the list cannot be read.
	Revoked(ctx context.Context, nodes Nodes, names []string, install bool) ([]Revoked, error)
	// Refresh lists rs as revoked now, through nodes, and returns what it refreshed, for its caller
	// to word. It returns those it did not refresh, Listed when it read that they are revoked, and
	// a *NotRefreshedError naming them. On a partial cluster it refreshes none: it returns them
	// all with a *PartialClusterError.
	Refresh(ctx context.Context, nodes Nodes, rs []Revoked) (refreshed []Refreshed, failed []Revoked, err error)
	// Admit refuses to hand node what does says, such as "config apply delivers it a Kubernetes
	// share", with a *RevokedError while the flavor lists it as revoked and an
	// *UnknownRevokedError while no node says which nodes are. With install, node is about to be
	// installed.
	Admit(ctx context.Context, nodes Nodes, node, does string, install bool) error
	// NodeCAHolders are the cluster's nodes that hold the node CA and renew node certificates
	// with it.
	NodeCAHolders(c Cluster) []string
	// Prune drops the revoked nodes the finished rotation of kind left nothing to let back in,
	// and returns a line saying what it dropped; "" when the kind prunes nothing.
	Prune(ctx context.Context, nodes Nodes, kind clustersecrets.RotationKind) (string, error)
}

// Revoked is a node whose revocation a flavor is to refresh once it was handed certificates or CA
// material while revoked.
type Revoked struct {
	Node string
	// Listed is set when the flavor listed the node as revoked before it was handed what it got;
	// otherwise whether it was revoked is unknown.
	Listed bool
	// Later is set when whether the node is revoked can be read only once it is back from its
	// install.
	Later bool
	// Since is when a Listed node was revoked; zero when the flavor does not know.
	Since time.Time
}

// Refreshed is a revocation Refresh refreshed.
type Refreshed struct {
	Node string
	// Again is set when the node was no longer listed, so Refresh revoked it again: the list
	// dropped it, as a prune does, or it was unrevoked, after it was handed what it got.
	Again bool
	// Since is when the node is revoked from now on.
	Since time.Time
}

// RevokedSince says when a node was revoked, as "since 2026-12-02T10:41:07Z"; "at an unknown
// time" for the zero time.
func RevokedSince(t time.Time) string {
	if t.IsZero() {
		return "at an unknown time"
	}
	return "since " + t.UTC().Format(time.RFC3339)
}

// RevokedError is Admit's refusal of a node the flavor lists as revoked.
type RevokedError struct {
	// Node is the node refused.
	Node string
	// Since is when it was revoked; zero when the flavor does not know.
	Since time.Time
	// Does is what Admit was asked to let the node have, as Admit's does says it.
	Does string
}

func (e *RevokedError) Error() string {
	return fmt.Sprintf("%s is revoked %s, and %s only once it is unrevoked", e.Node, RevokedSince(e.Since), e.Does)
}

// UnknownRevokedError is Admit's refusal while no node says which nodes are revoked.
type UnknownRevokedError struct {
	Err  error
	Does string
}

func (e *UnknownRevokedError) Error() string {
	return fmt.Sprintf("%v; %s only once one does", e.Err, e.Does)
}

func (e *UnknownRevokedError) Unwrap() error { return e.Err }

// NotRefreshedError is Refresh's error: the revocations it could not refresh, each with why,
// and the nodes for which no node said whether they are revoked, with the error of that read.
type NotRefreshedError struct {
	Failed     []RefreshFailure
	Unknown    []string
	UnknownErr error
}

// RefreshFailure is a revocation Refresh could not refresh, with why.
type RefreshFailure struct {
	Node string
	Err  error
}

func (e *NotRefreshedError) Error() string {
	var msgs []string
	if len(e.Unknown) > 0 {
		msg := fmt.Sprintf("whether %v are revoked is unknown, so their revocations were not refreshed", e.Unknown)
		if e.UnknownErr != nil {
			msg = e.UnknownErr.Error() + "; " + msg
		}
		msgs = append(msgs, msg)
	}
	if len(e.Failed) > 0 {
		var nodes, why []string
		for _, f := range e.Failed {
			nodes, why = append(nodes, f.Node), append(why, f.Err.Error())
		}
		msgs = append(msgs, fmt.Sprintf("the revocations of %v were not refreshed (%v)", nodes, why))
	}
	return strings.Join(msgs, "\n")
}

// PartialClusterError is the error of a call that needs the documents of a cluster known without
// them, as chalkctl knows one without fleet documents.
type PartialClusterError struct{ Err error }

func (e *PartialClusterError) Error() string { return e.Err.Error() }
func (e *PartialClusterError) Unwrap() error { return e.Err }

// ClusterChecks is a flavor that checks a cluster's nodes together.
type ClusterChecks interface {
	// CheckCluster refuses the cluster's nodes when their documents do not go together, such as
	// nodes of one cluster that describe it differently.
	CheckCluster(c Cluster) error
	// ClusterWarnings are what the documents of the cluster's nodes together warrant a warning
	// for, such as a setting whose default leaves the cluster open.
	ClusterWarnings(c Cluster) []string
}

// Cluster is what a program knows of a cluster: chalkctl's fleet documents, a rotation's nodes,
// later a fleet's documents.
type Cluster interface {
	// Name is the cluster's name in messages.
	Name() string
	// Partial reports whether the cluster is known without its nodes' documents.
	Partial() bool
	// NodeNames are the cluster's nodes in name order; none on a partial cluster.
	NodeNames() []string
	// Documents are the node's documents after Set.NodeDocuments; none on a partial cluster.
	// Callers read them and never change them.
	Documents(node string) ([]config.Document, error)
}

// Nodes reaches a cluster's nodes with one set of credentials.
type Nodes interface {
	// Cluster is the cluster the nodes are of.
	Cluster() Cluster
	// Call runs fn on a connection to the installed node; fn's error names the node.
	Call(ctx context.Context, node string, fn func(conn *client.Conn) error) error
	// ViaFirst calls fn on the first of names that answers, moving on past those whose error next
	// accepts, and returns the node that answered. The error names the node that gave it.
	ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error)
}

// ViaFirst calls fn through call on the first of names that answers, moving on past those whose
// error next accepts, and returns the node that answered; the error names the node that gave it.
// It implements Nodes.ViaFirst on top of Nodes.Call.
func ViaFirst(ctx context.Context, call func(context.Context, string, func(*client.Conn) error) error, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	if len(names) == 0 {
		return "", errors.New("no node to ask")
	}
	var last error
	for _, name := range names {
		err := call(ctx, name, fn)
		if err == nil {
			return name, nil
		}
		last = Named(name, err)
		if !next(err) {
			return "", last
		}
	}
	return "", fmt.Errorf("none of %s answered: %w", strings.Join(names, ", "), last)
}

// Fetch returns a callback for Call and ViaFirst that runs rpc and keeps its response's message
// in *msg.
func Fetch[T any](msg **T, rpc func(conn *client.Conn) (*T, error)) func(conn *client.Conn) error {
	return func(conn *client.Conn) error {
		res, err := rpc(conn)
		if err == nil {
			*msg = res
		}
		return err
	}
}
