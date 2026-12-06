package clustersecrets

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/trevex/chalkos/pkg/pki"
)

// Revocation is a cutoff: node and client certificates of Name issued before IssuedBefore (by
// pki.IssuedAt) are refused everywhere; a certificate issued later is valid, so a node reinstalled
// under its name works again.
type Revocation struct {
	Name         string    `json:"name"`
	IssuedBefore time.Time `json:"issuedBefore"`
	Reason       string    `json:"reason,omitempty"`
}

// Revocations is the revocation list.
type Revocations struct {
	Version uint64       `json:"version"`
	Entries []Revocation `json:"entries"`
}

// Retired is the list of names that can never be issued again.
type Retired struct {
	Version uint64   `json:"version"`
	Names   []string `json:"names"`
}

// SignedList is a list as the secrets file keeps and nodes receive it: its JSON and the OS CA's
// signature over those bytes.
type SignedList struct {
	Version   uint64 `json:"version"`
	List      []byte `json:"list"`
	Signature []byte `json:"signature"`
}

// startLists gives a new secrets file its first trust generation and two empty lists of version
// one, signed with its OS CA.
func (s *Secrets) startLists() error {
	s.TrustGeneration = 1
	if err := s.signRevocations(Revocations{Version: 1}); err != nil {
		return err
	}
	return s.signRetired(Retired{Version: 1})
}

// raiseTrust moves the trust generation on: what nodes trust or refuse changed.
func (s *Secrets) raiseTrust() { s.TrustGeneration++ }

func (s *Secrets) signRevocations(r Revocations) error {
	if r.Entries == nil {
		r.Entries = []Revocation{}
	}
	slices.SortFunc(r.Entries, func(a, b Revocation) int { return strings.Compare(a.Name, b.Name) })
	list, err := s.sign(r.Version, r)
	if err != nil {
		return fmt.Errorf("revocations: %w", err)
	}
	s.Revocations = list
	return nil
}

func (s *Secrets) signRetired(r Retired) error {
	if r.Names == nil {
		r.Names = []string{}
	}
	slices.Sort(r.Names)
	list, err := s.sign(r.Version, r)
	if err != nil {
		return fmt.Errorf("retired: %w", err)
	}
	s.Retired = list
	return nil
}

func (s Secrets) sign(version uint64, v any) (SignedList, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return SignedList{}, err
	}
	sig, err := pki.SignList(s.OSCA, data)
	if err != nil {
		return SignedList{}, err
	}
	return SignedList{Version: version, List: data, Signature: sig}, nil
}

// resignLists signs both lists anew with the OS CA, as its rotation's switch makes a new one
// the one that signs.
func (s *Secrets) resignLists() error {
	rev, err := s.RevocationList()
	if err != nil {
		return err
	}
	ret, err := s.RetiredList()
	if err != nil {
		return err
	}
	if err := s.signRevocations(rev); err != nil {
		return err
	}
	return s.signRetired(ret)
}

// RevocationList decodes the revocation list.
func (s Secrets) RevocationList() (Revocations, error) {
	var r Revocations
	if err := decodeList(s.Revocations, &r, &r.Version); err != nil {
		return Revocations{}, fmt.Errorf("revocations: %w", err)
	}
	return r, nil
}

// RetiredList decodes the list of retired names.
func (s Secrets) RetiredList() (Retired, error) {
	var r Retired
	if err := decodeList(s.Retired, &r, &r.Version); err != nil {
		return Retired{}, fmt.Errorf("retired: %w", err)
	}
	return r, nil
}

func decodeList(l SignedList, v any, version *uint64) error {
	d := json.NewDecoder(bytes.NewReader(l.List))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("parse the list: %w", err)
	}
	if *version != l.Version {
		return fmt.Errorf("the list is version %d, but is kept as version %d", *version, l.Version)
	}
	return nil
}

// validateLists checks the trust generation and that both lists decode and verify under the OS
// CAs nodes trust.
func (s Secrets) validateLists() error {
	if s.TrustGeneration == 0 {
		return errors.New("trustGeneration must be 1 or more")
	}
	cas, err := pki.ParseBundle(s.OSCABundle())
	if err != nil {
		return fmt.Errorf("the OS CAs: %w", err)
	}
	rev, err := s.RevocationList()
	if err != nil {
		return err
	}
	if err := pki.VerifyList(cas, s.Revocations.List, s.Revocations.Signature); err != nil {
		return fmt.Errorf("revocations: %w", err)
	}
	for _, e := range rev.Entries {
		if e.Name == "" || e.IssuedBefore.IsZero() {
			return errors.New("revocations: an entry needs a name and issuedBefore")
		}
	}
	if _, err := s.RetiredList(); err != nil {
		return err
	}
	if err := pki.VerifyList(cas, s.Retired.List, s.Retired.Signature); err != nil {
		return fmt.Errorf("retired: %w", err)
	}
	return nil
}

// Revoke refuses certificates of name issued before now, to the second: it adds the cutoff to
// the revocation list, or moves the one there, raises the list's version and the trust
// generation, and signs the list anew.
func (s *Secrets) Revoke(name, reason string, now time.Time) (Revocation, error) {
	if name == "" {
		return Revocation{}, errors.New("revoke: name a node or client")
	}
	return s.setCutoff(Revocation{Name: name, IssuedBefore: now.UTC().Truncate(time.Second), Reason: reason})
}

// MoveCutoff moves the cutoff of a revoked name past a certificate issued at issued, keeping its
// reason, so a certificate handed to a revoked node leaves it revoked. A name without a cutoff
// keeps none.
func (s *Secrets) MoveCutoff(name string, issued time.Time) (Revocation, bool, error) {
	cutoff, ok := s.CutoffOf(name)
	if !ok || cutoff.After(issued) {
		return Revocation{}, false, nil
	}
	rev, err := s.RevocationList()
	if err != nil {
		return Revocation{}, false, err
	}
	i := slices.IndexFunc(rev.Entries, func(e Revocation) bool { return e.Name == name })
	e := rev.Entries[i]
	e.IssuedBefore = issued.UTC().Truncate(time.Second).Add(time.Second)
	e, err = s.setCutoff(e)
	return e, err == nil, err
}

func (s *Secrets) setCutoff(e Revocation) (Revocation, error) {
	rev, err := s.RevocationList()
	if err != nil {
		return Revocation{}, err
	}
	rev.Entries = slices.DeleteFunc(rev.Entries, func(x Revocation) bool { return x.Name == e.Name })
	rev.Entries = append(rev.Entries, e)
	rev.Version++
	if err := s.signRevocations(rev); err != nil {
		return Revocation{}, err
	}
	s.raiseTrust()
	return e, nil
}

// Retire adds name to the retired names, which are never issued again. Retiring a retired name
// changes nothing.
func (s *Secrets) Retire(name string) (changed bool, err error) {
	if name == "" {
		return false, errors.New("retire: name a node")
	}
	ret, err := s.RetiredList()
	if err != nil {
		return false, err
	}
	if slices.Contains(ret.Names, name) {
		return false, nil
	}
	ret.Names = append(ret.Names, name)
	ret.Version++
	if err := s.signRetired(ret); err != nil {
		return false, err
	}
	s.raiseTrust()
	return true, nil
}

// Unrevoke drops name's cutoff. A retired name stays retired.
func (s *Secrets) Unrevoke(name string) error {
	if s.IsRetired(name) {
		return fmt.Errorf("%s is retired, and retired names can't be restored; a replacement node needs a new name", name)
	}
	rev, err := s.RevocationList()
	if err != nil {
		return err
	}
	n := len(rev.Entries)
	rev.Entries = slices.DeleteFunc(rev.Entries, func(e Revocation) bool { return e.Name == name })
	if len(rev.Entries) == n {
		return fmt.Errorf("%s is not revoked", name)
	}
	rev.Version++
	if err := s.signRevocations(rev); err != nil {
		return err
	}
	s.raiseTrust()
	return nil
}

// Lifetime is a validity the secrets file keeps as Go writes a duration, as "17520h0m0s".
type Lifetime time.Duration

func (l Lifetime) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(l).String()) }

func (l *Lifetime) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*l = Lifetime(d)
	return nil
}

// RaiseClientLifetime records ttl as the longest client lifetime when it is longer than the one
// recorded, and reports whether it was.
func (s *Secrets) RaiseClientLifetime(ttl time.Duration) bool {
	if ttl <= time.Duration(s.LongestClientLifetime) {
		return false
	}
	s.LongestClientLifetime = Lifetime(ttl)
	return true
}

// PruneRevocations drops the cutoffs that lie further before now than the longest a certificate
// lives, a node's or the longest client's issued: every certificate they refuse has expired. An
// entry a cluster's pending revocations name stays, and retired names are never pruned.
func (s *Secrets) PruneRevocations(now time.Time) (pruned []string, err error) {
	rev, err := s.RevocationList()
	if err != nil {
		return nil, err
	}
	pending := s.pendingNames()
	lifetime := max(pki.LeafValidity, time.Duration(s.LongestClientLifetime))
	rev.Entries = slices.DeleteFunc(rev.Entries, func(e Revocation) bool {
		if pending[e.Name] || !e.IssuedBefore.Add(lifetime).Before(now) {
			return false
		}
		pruned = append(pruned, e.Name)
		return true
	})
	if len(pruned) == 0 {
		return nil, nil
	}
	rev.Version++
	if err := s.signRevocations(rev); err != nil {
		return nil, err
	}
	s.raiseTrust()
	return pruned, nil
}

// IsRetired reports whether name is retired.
func (s Secrets) IsRetired(name string) bool {
	ret, err := s.RetiredList()
	return err == nil && slices.Contains(ret.Names, name)
}

// CutoffOf is name's cutoff: certificates issued before it are refused.
func (s Secrets) CutoffOf(name string) (time.Time, bool) {
	rev, err := s.RevocationList()
	if err != nil {
		return time.Time{}, false
	}
	for _, e := range rev.Entries {
		if e.Name == name {
			return e.IssuedBefore, true
		}
	}
	return time.Time{}, false
}
