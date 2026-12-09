package clustersecrets

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// Phase is a phase of a rotation.
type Phase string

// The phases of a rotation, in order. Accept makes every node trust the new value besides the
// old one; Switch issues or signs with the new value; Refresh issues again what the old value
// issued; Finish removes the old value.
const (
	PhaseAccept  Phase = "accept"
	PhaseSwitch  Phase = "switch"
	PhaseRefresh Phase = "refresh"
	PhaseFinish  Phase = "finish"
)

var phases = []Phase{PhaseAccept, PhaseSwitch, PhaseRefresh, PhaseFinish}

// Rotation is a rotation in progress. Target is "ca", "node-issuer", a material or a group; Materials
// are the materials it changes, fixed when it begins, so a declaration that moves a material to
// another group meanwhile changes nothing.
type Rotation struct {
	Target    string   `json:"target"`
	Materials []string `json:"materials,omitempty"`
	Phase     Phase    `json:"phase"`
	// Applied is set once every node confirmed the phase.
	Applied bool `json:"applied,omitempty"`
	// Begun is when the rotation began; with Target it tells one rotation from the next.
	Begun time.Time `json:"begun"`
	// Switched is when every node applied the switch: tokens signed with the old key until then
	// are renewed within the cluster's token lifetime of it.
	Switched time.Time `json:"switched,omitzero"`
	// Refreshed is when every node last applied the refresh: a finish guard's expectWithin
	// counts from it.
	Refreshed time.Time `json:"refreshed,omitzero"`
	// LateSwitch is set in the refresh phase once a node that missed the switch, as one added
	// since, is to be sent it: the refresh recorded applied next moves Switched to then. The
	// finish waits for it.
	LateSwitch bool `json:"lateSwitch,omitempty"`
	// CrossSigned are, from the begin of a rotation to its finish, each new CA cross-signed by the
	// old one, PEM, by material: ca in a rotation of the cluster CA, else the name of an x509-ca
	// material whose declaration sets crossSign. One record rotates one target, so the key ca is
	// the cluster CA's in a record of the cluster CA and the material's in a record of its group.
	// Holders serve the cross certificate after their chain, so a client that trusts the old CA
	// alone verifies a certificate of the new one.
	CrossSigned map[string]string `json:"crossSigned,omitempty"`
}

// String names the rotation and its phase and never prints a key.
func (r Rotation) String() string {
	return fmt.Sprintf("clustersecrets.Rotation{target: %s, phase: %s, applied: %v}", r.Target, r.Phase, r.Applied)
}

// GoString redacts like String.
func (r Rotation) GoString() string { return r.String() }

// clone is a copy of the record that shares nothing with it.
func (r *Rotation) clone() *Rotation {
	if r == nil {
		return nil
	}
	c := *r
	c.Materials = slices.Clone(r.Materials)
	c.CrossSigned = maps.Clone(r.CrossSigned)
	return &c
}

// isCA reports whether the record rotates the cluster CA.
func (r *Rotation) isCA() bool { return r != nil && r.Target == TargetCA }

// covers reports whether the record rotates the material of the name, the node issuer as
// materials.NodeIssuer. The cluster CA's rotation covers no material: isCA tells it.
func (r *Rotation) covers(name string) bool {
	if r == nil {
		return false
	}
	if name == materials.NodeIssuer {
		return r.Target == TargetNodeIssuer
	}
	return slices.Contains(r.Materials, name)
}

// RotationTarget is the target of the rotation the file records; the zero Target when none runs.
func (s Secrets) RotationTarget() Target {
	if s.Rotation == nil {
		return Target{}
	}
	return Target{Cluster: s.Cluster, Name: s.Rotation.Target}
}

// Effective is the material of the name as the cluster's nodes receive it, the node issuer as
// materials.NodeIssuer: during the accept phase of a rotation of it, the public part of its next
// value is accepted besides the current one. The node issuer re-signed by a new cluster CA keeps
// its key and is not accepted: nodes trust it through the cluster CAs.
func (s Secrets) Effective(name string) (Material, error) {
	var m Material
	if name == materials.NodeIssuer {
		m = s.NodeIssuer
	} else if have := s.Materials[name]; have != nil {
		m = *have
	} else {
		return Material{}, fmt.Errorf("no material %s", name)
	}
	m = m.clone()
	if m.Next != nil && (name != materials.NodeIssuer || s.Rotation.covers(name)) {
		pub, err := publicOf(m.Type, *m.Next)
		if err != nil {
			return Material{}, fmt.Errorf("material %s: the next value: %w", name, err)
		}
		m.Accepted = append(m.Accepted, pub)
	}
	m.Next = nil
	return m, nil
}

// cas lists every CA of the secrets file, also those accepted and next, for RequireDistinctCAs:
// the cluster CA, the node issuer and the x509-ca materials. The node issuer a new cluster CA
// signs anew keeps its key and is left out.
func (s Secrets) cas() []pki.NamedCA {
	var cas []pki.NamedCA
	material := func(path string, m *Material, next bool) {
		cas = append(cas, pki.NamedCA{Name: path, CA: m.Current.CertKey()})
		for i, a := range m.Accepted {
			cas = append(cas, pki.NamedCA{Name: fmt.Sprintf("%s.accepted[%d]", path, i), CA: pki.CertKey{Certificate: a.Certificate}})
		}
		if next && m.Next != nil {
			cas = append(cas, pki.NamedCA{Name: path + ".next", CA: m.Next.CertKey()})
		}
	}
	material("ca", &s.CA, true)
	material("nodeIssuer", &s.NodeIssuer, s.Rotation.covers(materials.NodeIssuer))
	for _, name := range slices.Sorted(maps.Keys(s.Materials)) {
		if m := s.Materials[name]; m != nil && m.Type == materials.X509CA {
			material("materials."+name, m, true)
		}
	}
	return cas
}

// CrossSigned is the new cluster CA cross-signed by the old one, PEM, while a rotation of the
// cluster CA records it; empty otherwise.
func (s Secrets) CrossSigned() string {
	if !s.Rotation.isCA() {
		return ""
	}
	return s.Rotation.CrossSigned[TargetCA]
}

// CrossSignedOf is the cross certificate of the x509-ca material name while a rotation of it
// records one, before its finish; empty otherwise.
func (s Secrets) CrossSignedOf(name string) string {
	if r := s.Rotation; !r.isCA() && r.covers(name) {
		return r.CrossSigned[name]
	}
	return ""
}

// validateCross checks the cross certificates the record holds: before the finish of a rotation
// of the cluster CA, the new cluster CA signed by the old one under ca; before the finish of
// another rotation, those of x509-ca materials it changes, each the new CA signed by the old one;
// none otherwise.
func (s Secrets) validateCross() error {
	r := s.Rotation
	switch {
	case r == nil:
		return nil
	case r.isCA() && r.Phase != PhaseFinish && r.CrossSigned[TargetCA] == "":
		return fmt.Errorf("rotation: the %s phase of the cluster CA's rotation records no cross certificate", r.Phase)
	}
	for _, name := range slices.Sorted(maps.Keys(r.CrossSigned)) {
		path := "rotation.crossSigned." + name
		var held *Material
		switch m := s.Materials[name]; {
		case r.Phase == PhaseFinish:
			return fmt.Errorf("%s: a cross certificate after the finish", path)
		case r.isCA() && name == TargetCA:
			held = &s.CA
		case r.isCA() || !r.covers(name) || m == nil || m.Type != materials.X509CA:
			return fmt.Errorf("%s: no x509-ca the rotation changes", path)
		default:
			held = m
		}
		next, old := held.Current.Certificate, ""
		if r.Phase == PhaseAccept {
			next, old = held.Next.Certificate, held.Current.Certificate
		} else {
			old = held.Accepted[0].Certificate
		}
		cross, err := pki.ParseOneCertificate(r.CrossSigned[name])
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		nextCert, err := pki.ParseCertificate([]byte(next))
		if err != nil {
			return err
		}
		oldCert, err := pki.ParseCertificate([]byte(old))
		if err != nil {
			return err
		}
		if err := pki.CheckCrossSigned(cross, nextCert, oldCert); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return nil
}

// validatePhase checks a record's phase and the times and marks that go with it.
func (r *Rotation) validatePhase(path string) error {
	switch {
	case !slices.Contains(phases, r.Phase):
		return fmt.Errorf("%s: unknown phase %q", path, r.Phase)
	case (r.Phase == PhaseSwitch && r.Applied || r.Phase == PhaseRefresh) && r.Switched.IsZero():
		return fmt.Errorf("%s: the switch has no time", path)
	case r.LateSwitch && r.Phase != PhaseRefresh:
		return fmt.Errorf("%s: a late switch outside the refresh phase", path)
	case !r.Refreshed.IsZero() && r.Phase != PhaseRefresh && r.Phase != PhaseFinish:
		return fmt.Errorf("%s: a refresh time before the refresh", path)
	}
	return nil
}

// validateRotation checks the rotation the file records against what it holds: a record names
// materials the file holds, each with a next value in the accept phase and one old value accepted
// from the switch to the refresh, the node issuer's until the record ends. The cluster CA holds a
// next value in its accept phase and the old one accepted from its switch to its refresh. A
// material outside the record holds neither; the node issuer holds a next value during the
// cluster CA's accept phase alone, re-signed by the new CA with its key.
func (s Secrets) validateRotation() error {
	r := s.Rotation
	if r != nil {
		special := r.Target == TargetCA || r.Target == TargetNodeIssuer
		switch {
		case r.Target == "":
			return errors.New("rotation: no target")
		case special && len(r.Materials) > 0:
			return fmt.Errorf("rotation: the rotation of %s changes no material", r.Target)
		case !special && len(r.Materials) == 0:
			return fmt.Errorf("rotation: the rotation of %s changes no material", r.Target)
		}
		if err := r.validatePhase("rotation"); err != nil {
			return err
		}
		for i, m := range r.Materials {
			if s.Materials[m] == nil {
				return fmt.Errorf("rotation: the file holds no material %s", m)
			}
			if slices.Contains(r.Materials[:i], m) {
				return fmt.Errorf("rotation: names the material %s twice", m)
			}
		}
	}
	caAccepting, caNext := 0, false
	if r.isCA() {
		caNext = r.Phase == PhaseAccept
		if r.Phase == PhaseSwitch || r.Phase == PhaseRefresh {
			caAccepting = 1
		}
	}
	switch {
	case len(s.CA.Accepted) != caAccepting && r.isCA():
		return fmt.Errorf("ca: the %s phase of the rotation accepts %d cluster CAs besides the one that issues, not %d", r.Phase, len(s.CA.Accepted), caAccepting)
	case len(s.CA.Accepted) != caAccepting:
		return errors.New("ca: accepts an old cluster CA, but no rotation of it runs")
	case caNext && s.CA.Next == nil:
		return errors.New("ca: the next cluster CA is missing in the accept phase")
	case !caNext && s.CA.Next != nil:
		return errors.New("ca: holds a next cluster CA outside the accept phase of its rotation")
	}
	check := func(name string, m *Material) error {
		at := "materials." + name
		if name == materials.NodeIssuer {
			at = "nodeIssuer"
		}
		accepting, next := 0, false
		switch {
		case r.covers(name):
			next = r.Phase == PhaseAccept
			if r.Phase == PhaseSwitch || r.Phase == PhaseRefresh || r.Phase == PhaseFinish && name == materials.NodeIssuer {
				accepting = 1
			}
		case name == materials.NodeIssuer && r.isCA():
			next = r.Phase == PhaseAccept
		}
		switch {
		case len(m.Accepted) != accepting && r.covers(name):
			return fmt.Errorf("%s: the %s phase of the rotation accepts %d values besides the current one; a rotation accepts exactly %d", at, r.Phase, len(m.Accepted), accepting)
		case len(m.Accepted) != accepting:
			return fmt.Errorf("%s: accepts old values, but no rotation of it runs", at)
		case next && m.Next == nil:
			return fmt.Errorf("%s: the next value is missing in the accept phase", at)
		case !next && m.Next != nil:
			return fmt.Errorf("%s: holds a next value outside the accept phase of a rotation of it", at)
		}
		return nil
	}
	if err := check(materials.NodeIssuer, &s.NodeIssuer); err != nil {
		return err
	}
	if n := s.NodeIssuer.Next; n != nil {
		ca := s.CA.Current.Certificate
		if r.isCA() && s.CA.Next != nil {
			ca = s.CA.Next.Certificate
		}
		if err := pki.ValidateNodeIssuer(n.CertKey(), ca); err != nil {
			return fmt.Errorf("nodeIssuer.next: %w", err)
		}
		if err := issuerNames(n.Certificate, s.Cluster); err != nil {
			return fmt.Errorf("nodeIssuer.next: %w", err)
		}
		if r.isCA() && n.Key != s.NodeIssuer.Current.Key {
			return errors.New("nodeIssuer.next: the node issuer re-signed by the new cluster CA has another key")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.Materials)) {
		if err := check(name, s.Materials[name]); err != nil {
			return err
		}
	}
	return s.validateCross()
}

// ErrRotationRuns is the error of a rotation that would begin while another of the same cluster
// runs: one rotation runs per cluster.
type ErrRotationRuns struct {
	Target Target
	Phase  Phase
}

func (e *ErrRotationRuns) Error() string {
	return fmt.Sprintf("rotation %s is in its %s phase; finish it first", e.Target, e.Phase)
}

// BeginRotation begins rotating t: it generates each of t's materials anew from d, the declarations
// of the cluster's images, into Next (a new node issuer from the cluster CA for node-issuer; a new
// cluster CA, and the node issuer re-signed by it, for ca), and records the rotation in its accept
// phase. A material is generated from its declaration as it is now, so a changed subject, lifetime
// or algorithm is adopted, and its Declaration takes the declaration's digest.
func (s *Secrets) BeginRotation(t Target, d *materials.Declarations, now time.Time) error {
	if err := s.CheckCluster(t.Cluster); err != nil {
		return err
	}
	if r := s.Rotation; r != nil {
		return &ErrRotationRuns{Target: s.RotationTarget(), Phase: r.Phase}
	}
	if t.IsCA() {
		return s.beginCA(now)
	}
	names, err := t.Materials(d)
	if err != nil {
		return err
	}
	s.own()
	if t.IsNodeIssuer() {
		issuer, err := pki.NewNodeIssuer(s.CA.Current.CertKey(), t.Cluster, now)
		if err != nil {
			return err
		}
		s.NodeIssuer.Next = &Value{Certificate: issuer.Certificate, Key: issuer.Key}
	}
	crosses := map[string]string{}
	for _, name := range names {
		declared, have := d.Materials[name], s.Materials[name]
		switch {
		case have == nil:
			return fmt.Errorf("cluster %s holds no material %s; generate it with chalkctl secrets sync --cluster %s", t.Cluster, name, t.Cluster)
		case have.Type != declared.Type:
			return fmt.Errorf("material %s/%s is a %s in the secrets file and a %s in the image's declarations; declare it under a new name", t.Cluster, name, have.Type, declared.Type)
		}
		// The switch accepts the current value besides the next one, as a root: a CA the file was
		// given by hand that is no root could never be switched away from.
		if have.Type == materials.X509CA {
			if err := pki.ValidateRoot(have.Current.Certificate); err != nil {
				return fmt.Errorf("material %s/%s: the current CA cannot be accepted after the switch: %w", t.Cluster, name, err)
			}
		}
		next, err := GenerateValue(declared, now)
		if err != nil {
			return fmt.Errorf("material %s/%s: %w", t.Cluster, name, err)
		}
		if next.Name != "" {
			// A name of its own for every key: ciphertexts carry it, and one under a name used
			// before would be tried with the wrong key.
			taken := func(n string) bool {
				return n == have.Current.Name || slices.ContainsFunc(have.Accepted, func(a Value) bool { return a.Name == n })
			}
			base := next.Name
			for i := 2; taken(next.Name); i++ {
				next.Name = fmt.Sprintf("%s-%d", base, i)
			}
		}
		if have.Type == materials.X509CA && declared.CrossSign {
			cross, err := pki.CrossSign(have.Current.CertKey(), next.Certificate, 1, now)
			var short *pki.PathTooShortError
			switch {
			case errors.As(err, &short):
				// A CA made before crossSign was set: this rotation goes without; its new CA
				// can be cross-signed at the next.
			case err != nil:
				return fmt.Errorf("material %s/%s: %w", t.Cluster, name, err)
			default:
				crosses[name] = cross
			}
		}
		have.Next, have.Declaration = &next, declared.Digest()
	}
	s.Rotation = &Rotation{Target: t.Name, Materials: names, Phase: PhaseAccept, Begun: now.UTC()}
	if len(crosses) > 0 {
		s.Rotation.CrossSigned = crosses
	}
	s.raiseTrustOf(t.Name)
	return s.Validate()
}

// raiseTrustOf raises the trust generation for a phase of a rotation that changes what nodes
// trust: the cluster CA's and the node issuer's.
func (s *Secrets) raiseTrustOf(target string) {
	if target == TargetCA || target == TargetNodeIssuer {
		s.raiseTrust()
	}
}

// beginCA begins the cluster CA's rotation: a new CA, cross-signed by the old one, and the node
// issuer signed anew by it with its key, so the node certificates it issued verify under either
// CA.
func (s *Secrets) beginCA(now time.Time) error {
	root, err := pki.NewClusterCA(s.Cluster, now)
	if err != nil {
		return err
	}
	cross, err := pki.CrossSign(s.CA.Current.CertKey(), root.Certificate, 2, now)
	var short *pki.PathTooShortError
	if errors.As(err, &short) {
		return fmt.Errorf("%w; it was made before cluster CAs were cross-signed", err)
	}
	if err != nil {
		return err
	}
	resigned, err := pki.ResignNodeIssuer(root, s.NodeIssuer.Current.CertKey(), now)
	if err != nil {
		return err
	}
	s.own()
	s.CA.Next = &Value{Certificate: root.Certificate, Key: root.Key}
	s.NodeIssuer.Next = &Value{Certificate: resigned.Certificate, Key: resigned.Key}
	s.Rotation = &Rotation{Target: TargetCA, Phase: PhaseAccept, Begun: now.UTC(), CrossSigned: map[string]string{TargetCA: cross}}
	s.raiseTrust()
	return s.Validate()
}

// record is the record a phase method changes: a copy the secrets own.
func (s *Secrets) record() (*Rotation, error) {
	if s.Rotation == nil {
		return nil, fmt.Errorf("no rotation of cluster %s runs", s.Cluster)
	}
	s.own()
	return s.Rotation, nil
}

// requirePhase is the record once every node applied phase: the next phase follows it.
func (s *Secrets) requirePhase(phase Phase) (*Rotation, error) {
	r, err := s.record()
	if err != nil {
		return nil, err
	}
	if r.Phase != phase || !r.Applied {
		state := "not applied on every node yet"
		if r.Applied {
			state = "applied"
		}
		return nil, fmt.Errorf("rotation %s is in its %s phase, %s; the next phase follows the %s phase applied on every node", s.RotationTarget(), r.Phase, state, phase)
	}
	return r, nil
}

// RecordApplied records that every node applied the phase the rotation is in, at now. The switch
// keeps the time: tokens signed with the old service-account key expire within the cluster's token
// lifetime of it, and some control planes signed with the old key until every node applied it. So
// does a refresh after MarkLateSwitch.
func (s *Secrets) RecordApplied(now time.Time) error {
	r, err := s.record()
	if err != nil {
		return err
	}
	r.Applied = true
	if r.Phase == PhaseSwitch || r.LateSwitch {
		r.Switched = now.UTC()
	}
	if r.Phase == PhaseRefresh {
		r.Refreshed = now.UTC()
	}
	r.LateSwitch = false
	return s.Validate()
}

// MarkLateSwitch records, in the refresh phase, that a node that missed the switch is to be sent
// it, before it is: the refresh recorded applied next moves Switched to then, so it stays when
// every node last applied the switch, whatever forgets the delivery in between.
func (s *Secrets) MarkLateSwitch() error {
	r, err := s.record()
	if err != nil {
		return err
	}
	if r.Phase != PhaseRefresh {
		return fmt.Errorf("rotation %s is not in its refresh phase", s.RotationTarget())
	}
	r.LateSwitch = true
	return s.Validate()
}

// acceptedEverywhere is the record once every node accepts its new values, else nil.
func (s Secrets) acceptedEverywhere() *Rotation {
	if r := s.Rotation; r != nil && r.Phase == PhaseAccept && r.Applied {
		return r
	}
	return nil
}

// IssuerOf is the x509-ca material that leaves are issued from, chosen as ClientCA chooses the
// cluster CA: its Next once every node accepts it during a rotation that covers it, so a leaf
// issued then keeps working after the rotation's finish, else its Current.
func (s Secrets) IssuerOf(material string) (pki.CertKey, error) {
	m, ok := s.Materials[material]
	if !ok || m == nil {
		return pki.CertKey{}, fmt.Errorf("cluster %s holds no material %s; generate it with chalkctl secrets sync --cluster %s", s.Cluster, material, s.Cluster)
	}
	if m.Type != materials.X509CA {
		return pki.CertKey{}, fmt.Errorf("materials.%s is %s, not %s", material, m.Type, materials.X509CA)
	}
	if m.Next != nil && s.acceptedEverywhere().covers(material) {
		return m.Next.CertKey(), nil
	}
	return m.Current.CertKey(), nil
}

// PublicValues are the public parts of an x509-ca's or a signing key's values as an operation's
// output holds them: the value that issues or signs, chosen as IssuerOf chooses it, and every
// value trusted for it: the current one, those accepted and, once every node accepts it, the
// next. The next value is trusted from when it issues, not from the begin, so an output made from
// these changes at two points of a rotation alone: when the accept phase is applied and at the
// finish. An x509-ca's values are certificates, a signing key's public keys.
func (s Secrets) PublicValues(name string) (issuing Value, trusted []Value, err error) {
	m, ok := s.Materials[name]
	if !ok || m == nil {
		return Value{}, nil, fmt.Errorf("cluster %s holds no material %s", s.Cluster, name)
	}
	if m.Type != materials.X509CA && m.Type != materials.SigningKey {
		return Value{}, nil, fmt.Errorf("materials.%s is %s, neither %s nor %s", name, m.Type, materials.X509CA, materials.SigningKey)
	}
	if issuing, err = publicOf(m.Type, m.Current); err != nil {
		return Value{}, nil, fmt.Errorf("material %s: %w", name, err)
	}
	// The accepted values are kept public already.
	trusted = append([]Value{issuing}, m.Accepted...)
	if m.Next != nil && s.acceptedEverywhere().covers(name) {
		next, err := publicOf(m.Type, *m.Next)
		if err != nil {
			return Value{}, nil, fmt.Errorf("material %s: the next value: %w", name, err)
		}
		trusted, issuing = append(trusted, next), next
	}
	return issuing, trusted, nil
}

// ClientCA is the cluster CA client certificates are issued from: the new one once every node
// accepts it, so a client file issued during the rotation keeps working after its finish, else the
// issuing one.
func (s Secrets) ClientCA() pki.CertKey {
	if r := s.acceptedEverywhere(); r.isCA() && s.CA.Next != nil {
		return s.CA.Next.CertKey()
	}
	return s.CA.Current.CertKey()
}

// CABundle is the cluster CAs nodes and clients trust: the one that issues, then those accepted
// and, in a CA rotation's accept phase, the next.
func (s Secrets) CABundle() string {
	certs := []string{s.CA.Current.Certificate}
	for _, a := range s.CA.Accepted {
		certs = append(certs, a.Certificate)
	}
	if s.CA.Next != nil {
		certs = append(certs, s.CA.Next.Certificate)
	}
	return pki.Bundle(certs...)
}

// SwitchRotation makes the new values of the rotation the ones that issue or sign, and accepts the
// old ones in their place.
func (s *Secrets) SwitchRotation() error {
	r, err := s.requirePhase(PhaseAccept)
	if err != nil {
		return err
	}
	switch r.Target {
	case TargetCA:
		s.CA.Accepted = []Value{{Certificate: s.CA.Current.Certificate}}
		s.CA.Current, s.CA.Next = *s.CA.Next, nil
		s.NodeIssuer.Current, s.NodeIssuer.Next = *s.NodeIssuer.Next, nil
		// The new cluster CA signs from now on; nodes accepted it in the accept phase.
		if err := s.resignLists(); err != nil {
			return err
		}
	case TargetNodeIssuer:
		s.NodeIssuer.Accepted = []Value{{Certificate: s.NodeIssuer.Current.Certificate}}
		s.NodeIssuer.Current, s.NodeIssuer.Next = *s.NodeIssuer.Next, nil
	}
	for _, name := range r.Materials {
		m := s.Materials[name]
		old, err := publicOf(m.Type, m.Current)
		if err != nil {
			return fmt.Errorf("material %s/%s: %w", s.Cluster, name, err)
		}
		m.Accepted = []Value{old}
		m.Current, m.Next = *m.Next, nil
	}
	*r = Rotation{Target: r.Target, Materials: r.Materials, Phase: PhaseSwitch, Begun: r.Begun, CrossSigned: r.CrossSigned}
	s.raiseTrustOf(r.Target)
	return s.Validate()
}

// RefreshRotation moves a rotation whose switch every node applied to the refresh phase.
func (s *Secrets) RefreshRotation() error {
	r, err := s.requirePhase(PhaseSwitch)
	if err != nil {
		return err
	}
	r.Phase, r.Applied = PhaseRefresh, false
	return s.Validate()
}

// FinishRotation stops accepting the old values of a rotation whose refresh every node applied.
// The node issuer's old one stays accepted in the secrets until the rotation ends, so chalkctl
// reaches a node that missed the refresh.
func (s *Secrets) FinishRotation() error {
	r, err := s.requirePhase(PhaseRefresh)
	if err != nil {
		return err
	}
	if r.LateSwitch {
		return errors.New("a node that missed the switch was sent it; the refresh is recorded applied again before the finish")
	}
	if r.isCA() {
		s.CA.Accepted = nil
	}
	r.CrossSigned = nil
	for _, name := range r.Materials {
		s.Materials[name].Accepted = nil
	}
	r.Phase, r.Applied = PhaseFinish, false
	s.raiseTrustOf(r.Target)
	return s.Validate()
}

// EndRotation forgets a rotation whose finish every node applied, and a node issuer rotation's old
// node issuer.
func (s *Secrets) EndRotation() error {
	r, err := s.requirePhase(PhaseFinish)
	if err != nil {
		return err
	}
	if r.Target == TargetNodeIssuer {
		s.NodeIssuer.Accepted = nil
	}
	s.Rotation = nil
	s.raiseTrustOf(r.Target)
	return s.Validate()
}

// trustBundle is the bundle of a CA that issues and the certificates accepted besides it, the
// issuing one first.
func trustBundle(ca pki.CertKey, accepted []string) string {
	return pki.Bundle(append([]string{ca.Certificate}, accepted...)...)
}
