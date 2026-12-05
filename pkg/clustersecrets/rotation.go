package clustersecrets

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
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

// Accepted holds the OS CAs nodes and chalkctl still trust besides the one that issues, by
// certificate.
type Accepted struct {
	OSCA []string `json:"osCA,omitempty"`
}

// KubernetesAccepted holds what the Kubernetes components still trust besides what issues or
// signs: CA certificates, service-account public keys (PEM) and encryption keys, which decrypt
// but no longer encrypt.
type KubernetesAccepted struct {
	CA                 []string        `json:"ca,omitempty"`
	FrontProxyCA       []string        `json:"frontProxyCA,omitempty"`
	EtcdCA             []string        `json:"etcdCA,omitempty"`
	KubeletServingCA   []string        `json:"kubeletServingCA,omitempty"`
	ServiceAccountKeys []string        `json:"serviceAccountKeys,omitempty"`
	EncryptionKeys     []EncryptionKey `json:"encryptionKeys,omitempty"`
}

// String counts what is accepted and never prints an encryption key.
func (a KubernetesAccepted) String() string {
	return fmt.Sprintf("clustersecrets.KubernetesAccepted{ca: %d, frontProxyCA: %d, etcdCA: %d, kubeletServingCA: %d, serviceAccountKeys: %d, encryptionKeys: %v}",
		len(a.CA), len(a.FrontProxyCA), len(a.EtcdCA), len(a.KubeletServingCA), len(a.ServiceAccountKeys), a.EncryptionKeys)
}

// GoString redacts like String.
func (a KubernetesAccepted) GoString() string { return a.String() }

// EncryptionKey is a key the API server decrypts with, under the name its ciphertexts carry.
type EncryptionKey struct {
	Name string `json:"name"`
	Key  []byte `json:"key"`
}

// String names the key and never prints it.
func (k EncryptionKey) String() string {
	return fmt.Sprintf("clustersecrets.EncryptionKey{name: %s, redacted}", k.Name)
}

// GoString redacts like String.
func (k EncryptionKey) GoString() string { return k.String() }

// Fingerprint identifies the key without revealing it: a hash of the key, apart from the hashes
// of certificates.
func (k EncryptionKey) Fingerprint() string {
	sum := sha256.Sum256(append([]byte("chalkos encryption key\x00"), k.Key...))
	return hex.EncodeToString(sum[:])
}

// Rotation is a rotation in progress: of the OS CA at the top level of the secrets file, of one
// target of a cluster in the cluster's part. Target is "os-ca", "node-ca", a material or a group;
// Materials are the materials it changes, fixed when it begins, so a declaration that moves a
// material to another group meanwhile changes nothing.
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
	// LateSwitch is set in the refresh phase once a node that missed the switch, as one added
	// since, is to be sent it: the refresh recorded applied next moves Switched to then. The
	// finish waits for it.
	LateSwitch bool `json:"lateSwitch,omitempty"`
	// OSCA is the new OS CA of an OS CA rotation until its switch; the node CAs it re-signs are
	// each cluster's NodeCA.Next meanwhile.
	OSCA *pki.CertKey `json:"osCA,omitempty"`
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
	if r.OSCA != nil {
		ca := *r.OSCA
		c.OSCA = &ca
	}
	return &c
}

// covers reports whether the record rotates the cluster's material of the name, the node CA as
// materials.NodeCA.
func (r *Rotation) covers(name string) bool {
	if r == nil {
		return false
	}
	if name == materials.NodeCA {
		return r.Target == TargetNodeCA
	}
	return slices.Contains(r.Materials, name)
}

// RotationOf is the rotation recorded in the cluster, or the OS CA's for "": nil when none.
func (s Secrets) RotationOf(cluster string) *Rotation {
	if cluster == "" {
		return s.Rotation
	}
	if c := s.Clusters[cluster]; c != nil {
		return c.Rotation
	}
	return nil
}

// TargetOf is the target of the rotation recorded in the cluster, or the OS CA's for "".
func TargetOf(cluster string, r *Rotation) Target {
	return Target{Cluster: cluster, Name: r.Target}
}

// Effective is the cluster's material of the name as its nodes receive it: during the accept phase
// of a rotation of it, the public part of its next value is accepted besides the current one. The
// node CA re-signed by a new OS CA keeps its key and is not accepted: nodes trust it through the OS
// CAs.
func (c *Cluster) Effective(name string) (Material, error) {
	var m Material
	if name == materials.NodeCA {
		m = c.NodeCA
	} else if have := c.Materials[name]; have != nil {
		m = *have
	} else {
		return Material{}, fmt.Errorf("no material %s", name)
	}
	m = m.clone()
	if m.Next != nil && (name != materials.NodeCA || c.Rotation.covers(name)) {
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
// the OS CA, each cluster's node CA and x509-ca materials. The node CAs a new OS CA signs anew
// keep their keys and are left out.
func (s Secrets) cas() []pki.NamedCA {
	cas := []pki.NamedCA{{Name: "osCA", CA: s.OSCA}}
	add := func(name string, certs []string) {
		for i, c := range certs {
			cas = append(cas, pki.NamedCA{Name: fmt.Sprintf("%s[%d]", name, i), CA: pki.CertKey{Certificate: c}})
		}
	}
	add("accepted.osCA", s.Accepted.OSCA)
	material := func(path string, m *Material, next bool) {
		cas = append(cas, pki.NamedCA{Name: path, CA: m.Current.CertKey()})
		var accepted []string
		for _, a := range m.Accepted {
			accepted = append(accepted, a.Certificate)
		}
		add(path+".accepted", accepted)
		if next && m.Next != nil {
			cas = append(cas, pki.NamedCA{Name: path + ".next", CA: m.Next.CertKey()})
		}
	}
	for _, cluster := range s.ClusterNames() {
		c := s.Clusters[cluster]
		material("clusters."+cluster+".nodeCA", &c.NodeCA, c.Rotation.covers(materials.NodeCA))
		for _, name := range slices.Sorted(maps.Keys(c.Materials)) {
			if m := c.Materials[name]; m != nil && m.Type == materials.X509CA {
				material("clusters."+cluster+".materials."+name, m, true)
			}
		}
	}
	return cas
}

// validateRotation checks the rotations the file records: the OS CA's at the top level, one per
// cluster otherwise, each of a known phase with what it accepts and holds next as chalkctl records
// them, and nothing accepted or held next outside a rotation.
func (s Secrets) validateRotation() error {
	if r := s.Rotation; r != nil {
		if r.Target != TargetOSCA {
			return fmt.Errorf("rotation: the top-level rotation is the OS CA's, not of %q", r.Target)
		}
		if err := r.validatePhase("rotation"); err != nil {
			return err
		}
		accepting := 1
		if r.Phase == PhaseFinish {
			accepting = 0
		}
		if len(s.Accepted.OSCA) != accepting {
			return fmt.Errorf("rotation: the %s phase accepts %d OS CAs besides the one that issues, not %d", r.Phase, len(s.Accepted.OSCA), accepting)
		}
		if (r.Phase == PhaseAccept) != (r.OSCA != nil) {
			return errors.New("rotation.osCA belongs to the accept phase only")
		}
		if r.OSCA != nil {
			if err := pki.ValidateCA(*r.OSCA); err != nil {
				return fmt.Errorf("rotation.osCA: %w", err)
			}
			if err := requireAccepted("rotation.osCA", r.OSCA.Certificate, s.Accepted.OSCA); err != nil {
				return err
			}
		}
	} else if len(s.Accepted.OSCA) > 0 {
		return errors.New("the secrets file accepts an old OS CA, but no rotation of it runs")
	}
	for _, name := range s.ClusterNames() {
		if err := s.validateClusterRotation(name); err != nil {
			return err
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
	}
	return nil
}

// validateClusterRotation checks the cluster's record against its materials: a record names
// materials the cluster holds, each with a next value in the accept phase and one old value
// accepted from the switch to the refresh, the node CA's until the record ends. A material outside
// the record holds neither; the node CA holds a next value during the OS CA's accept phase alone,
// re-signed by the new OS CA.
func (s Secrets) validateClusterRotation(cluster string) error {
	c := s.Clusters[cluster]
	r, path := c.Rotation, "clusters."+cluster+".rotation"
	if r != nil {
		switch {
		case r.Target == TargetOSCA:
			return fmt.Errorf("%s: os-ca rotates at the top level of the file", path)
		case r.Target == "":
			return fmt.Errorf("%s: no target", path)
		case r.Target == TargetNodeCA && len(r.Materials) > 0:
			return fmt.Errorf("%s: the node CA's rotation changes no material", path)
		case r.Target != TargetNodeCA && len(r.Materials) == 0:
			return fmt.Errorf("%s: the rotation of %s changes no material", path, r.Target)
		case r.Target == TargetNodeCA && s.Rotation != nil:
			return fmt.Errorf("%s: the node CA rotates while the OS CA does, which re-signs it", path)
		case r.OSCA != nil:
			return fmt.Errorf("%s: a cluster's rotation holds no OS CA", path)
		}
		if err := r.validatePhase(path); err != nil {
			return err
		}
		for i, m := range r.Materials {
			if c.Materials[m] == nil {
				return fmt.Errorf("%s: the cluster holds no material %s", path, m)
			}
			if slices.Contains(r.Materials[:i], m) {
				return fmt.Errorf("%s: names the material %s twice", path, m)
			}
		}
	}
	check := func(name string, m *Material) error {
		at := "clusters." + cluster + ".materials." + name
		if name == materials.NodeCA {
			at = "clusters." + cluster + ".nodeCA"
		}
		accepting, next := 0, false
		switch {
		case r.covers(name):
			next = r.Phase == PhaseAccept
			if r.Phase == PhaseSwitch || r.Phase == PhaseRefresh || r.Phase == PhaseFinish && name == materials.NodeCA {
				accepting = 1
			}
		case name == materials.NodeCA && s.Rotation != nil:
			next = s.Rotation.Phase == PhaseAccept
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
	if err := check(materials.NodeCA, &c.NodeCA); err != nil {
		return err
	}
	if n := c.NodeCA.Next; n != nil {
		osCA := s.OSCA.Certificate
		if s.Rotation != nil && s.Rotation.OSCA != nil {
			osCA = s.Rotation.OSCA.Certificate
		}
		if err := pki.ValidateNodeCA(n.CertKey(), osCA); err != nil {
			return fmt.Errorf("clusters.%s.nodeCA.next: %w", cluster, err)
		}
		if err := nodeCANames(n.Certificate, cluster); err != nil {
			return fmt.Errorf("clusters.%s.nodeCA.next: %w", cluster, err)
		}
		if !r.covers(materials.NodeCA) && n.Key != c.NodeCA.Current.Key {
			return fmt.Errorf("clusters.%s.nodeCA.next: the node CA re-signed by the new OS CA has another key", cluster)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Materials)) {
		if err := check(name, c.Materials[name]); err != nil {
			return err
		}
	}
	return nil
}

// requireAccepted checks that a new value is among the accepted ones while it is accepted.
func requireAccepted(name, value string, accepted []string) error {
	if !slices.ContainsFunc(accepted, func(a string) bool { return strings.TrimSpace(a) == strings.TrimSpace(value) }) {
		return fmt.Errorf("%s is not accepted", name)
	}
	return nil
}

// ErrRotationRuns is the error of a rotation that would begin while another of the same cluster,
// or of the OS CA for "", runs: one rotation runs per cluster.
type ErrRotationRuns struct {
	Target Target
	Phase  Phase
}

func (e *ErrRotationRuns) Error() string {
	return fmt.Sprintf("rotation %s is in its %s phase; finish it first", e.Target, e.Phase)
}

// BeginRotation begins rotating t: it generates each of t's materials anew from d, the
// declarations of the cluster's images, into Next (a new node CA from the OS CA for node-ca; a new
// OS CA, and every cluster's node CA re-signed by it, for os-ca), and records the rotation in its
// accept phase. A material is generated from its declaration as it is now, so a changed subject,
// lifetime or algorithm is adopted, and its Declaration takes the declaration's digest.
func (s *Secrets) BeginRotation(t Target, d *materials.Declarations, now time.Time) error {
	if t.IsOSCA() {
		return s.beginOSCA(now)
	}
	c, err := s.ClusterOf(t.Cluster)
	if err != nil {
		return err
	}
	if r := c.Rotation; r != nil {
		return &ErrRotationRuns{Target: TargetOf(t.Cluster, r), Phase: r.Phase}
	}
	names, err := t.Materials(d)
	if err != nil {
		return err
	}
	if t.IsNodeCA() {
		if r := s.Rotation; r != nil {
			return fmt.Errorf("the OS CA rotates (rotate os-ca, phase %s); the OS CA rotation re-signs node CAs, so finish that first", r.Phase)
		}
	}
	s.own()
	c = s.Clusters[t.Cluster]
	if t.IsNodeCA() {
		nodeCA, err := pki.NewNodeCA(s.OSCA, t.Cluster, now)
		if err != nil {
			return err
		}
		c.NodeCA.Next = &Value{Certificate: nodeCA.Certificate, Key: nodeCA.Key}
	}
	for _, name := range names {
		declared, have := d.Materials[name], c.Materials[name]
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
		have.Next, have.Declaration = &next, declared.Digest()
	}
	c.Rotation = &Rotation{Target: t.Name, Materials: names, Phase: PhaseAccept, Begun: now.UTC()}
	s.raiseTrustOf(t.Name)
	return s.Validate()
}

// raiseTrustOf raises the trust generation for a phase of a rotation that changes what nodes
// trust: the OS CA's and a node CA's.
func (s *Secrets) raiseTrustOf(target string) {
	if target == TargetOSCA || target == TargetNodeCA {
		s.raiseTrust()
	}
}

// beginOSCA begins the OS CA's rotation.
func (s *Secrets) beginOSCA(now time.Time) error {
	if r := s.Rotation; r != nil {
		return &ErrRotationRuns{Target: Target{Name: TargetOSCA}, Phase: r.Phase}
	}
	for _, name := range s.ClusterNames() {
		if r := s.Clusters[name].Rotation; r != nil && r.Target == TargetNodeCA {
			return fmt.Errorf("the node CA of %s rotates (rotate %s/node-ca, phase %s); the OS CA rotation re-signs node CAs, so finish that first", name, name, r.Phase)
		}
	}
	root, err := pki.NewOSCA(now)
	if err != nil {
		return err
	}
	s.own()
	for _, name := range s.ClusterNames() {
		c := s.Clusters[name]
		resigned, err := pki.ResignNodeCA(root, c.NodeCA.Current.CertKey(), now)
		if err != nil {
			return fmt.Errorf("cluster %s: %w", name, err)
		}
		c.NodeCA.Next = &Value{Certificate: resigned.Certificate, Key: resigned.Key}
	}
	s.Accepted.OSCA = append(slices.Clone(s.Accepted.OSCA), root.Certificate)
	s.Rotation = &Rotation{Target: TargetOSCA, Phase: PhaseAccept, Begun: now.UTC(), OSCA: &root}
	s.raiseTrust()
	return s.Validate()
}

// recordOf is the record of the cluster, the OS CA's for "", which a phase method changes: a copy
// the secrets own.
func (s *Secrets) recordOf(cluster string) (*Rotation, error) {
	s.own()
	r := s.RotationOf(cluster)
	if r == nil {
		if cluster == "" {
			return nil, errors.New("no rotation of the OS CA runs")
		}
		return nil, fmt.Errorf("no rotation of cluster %s runs", cluster)
	}
	r = r.clone()
	if cluster == "" {
		s.Rotation = r
	} else {
		s.Clusters[cluster].Rotation = r
	}
	return r, nil
}

// requirePhase is the record of the cluster once every node applied phase: the next phase
// follows it.
func (s *Secrets) requirePhase(cluster string, phase Phase) (*Rotation, error) {
	r, err := s.recordOf(cluster)
	if err != nil {
		return nil, err
	}
	if r.Phase != phase || !r.Applied {
		state := "not applied on every node yet"
		if r.Applied {
			state = "applied"
		}
		return nil, fmt.Errorf("rotation %s is in its %s phase, %s; the next phase follows the %s phase applied on every node", TargetOf(cluster, r), r.Phase, state, phase)
	}
	return r, nil
}

// RecordApplied records that every node applied the phase the cluster's rotation is in ("" for
// the OS CA's), at now. The switch keeps the time: tokens signed with the old service-account key
// expire within the cluster's token lifetime of it, and some control planes signed with the old
// key until every node applied it. So does a refresh after MarkLateSwitch.
func (s *Secrets) RecordApplied(cluster string, now time.Time) error {
	r, err := s.recordOf(cluster)
	if err != nil {
		return err
	}
	r.Applied = true
	if r.Phase == PhaseSwitch || r.LateSwitch {
		r.Switched = now.UTC()
	}
	r.LateSwitch = false
	return s.Validate()
}

// MarkLateSwitch records, in the refresh phase, that a node that missed the switch is to be sent
// it, before it is: the refresh recorded applied next moves Switched to then, so it stays when
// every node last applied the switch, whatever forgets the delivery in between.
func (s *Secrets) MarkLateSwitch(cluster string) error {
	r, err := s.recordOf(cluster)
	if err != nil {
		return err
	}
	if r.Phase != PhaseRefresh {
		return fmt.Errorf("rotation %s is not in its refresh phase", TargetOf(cluster, r))
	}
	r.LateSwitch = true
	return s.Validate()
}

// acceptedEverywhere is the cluster's record ("" for the OS CA's) once every node accepts its new
// values, else nil.
func (s Secrets) acceptedEverywhere(cluster string) *Rotation {
	if r := s.RotationOf(cluster); r != nil && r.Phase == PhaseAccept && r.Applied {
		return r
	}
	return nil
}

// IssuerOf is the x509-ca material of the cluster that leaves are issued from, chosen as ClientCA
// chooses the OS CA: its Next once every node accepts it during a rotation that covers it, so a
// leaf issued then keeps working after the rotation's finish, else its Current.
func (s Secrets) IssuerOf(cluster, material string) (pki.CertKey, error) {
	c, err := s.ClusterOf(cluster)
	if err != nil {
		return pki.CertKey{}, err
	}
	m, ok := c.Materials[material]
	if !ok || m == nil {
		return pki.CertKey{}, fmt.Errorf("cluster %s holds no material %s; generate it with chalkctl secrets sync --cluster %s", cluster, material, cluster)
	}
	if m.Type != materials.X509CA {
		return pki.CertKey{}, fmt.Errorf("clusters.%s.materials.%s is %s, not %s", cluster, material, m.Type, materials.X509CA)
	}
	if m.Next != nil && s.acceptedEverywhere(cluster).covers(material) {
		return m.Next.CertKey(), nil
	}
	return m.Current.CertKey(), nil
}

// ClientCA is the OS CA client files are issued from: the new one once every node accepts it, so
// a client file issued during the rotation keeps working after its finish, else the issuing one.
func (s Secrets) ClientCA() pki.CertKey {
	if r := s.acceptedEverywhere(""); r != nil && r.OSCA != nil {
		return *r.OSCA
	}
	return s.OSCA
}

// SwitchRotation makes the new values of the cluster's rotation ("" for the OS CA's) the ones that
// issue or sign, and accepts the old ones in their place.
func (s *Secrets) SwitchRotation(cluster string) error {
	r, err := s.requirePhase(cluster, PhaseAccept)
	if err != nil {
		return err
	}
	if cluster == "" {
		s.Accepted.OSCA = []string{s.OSCA.Certificate}
		s.OSCA = *r.OSCA
		for _, name := range s.ClusterNames() {
			c := s.Clusters[name]
			if c.NodeCA.Next != nil {
				c.NodeCA.Current, c.NodeCA.Next = *c.NodeCA.Next, nil
			}
		}
		// The new OS CA signs from now on; nodes accepted it in the accept phase.
		if err := s.resignLists(); err != nil {
			return err
		}
	} else {
		c := s.Clusters[cluster]
		if r.Target == TargetNodeCA {
			c.NodeCA.Accepted = []Value{{Certificate: c.NodeCA.Current.Certificate}}
			c.NodeCA.Current, c.NodeCA.Next = *c.NodeCA.Next, nil
		}
		for _, name := range r.Materials {
			m := c.Materials[name]
			old, err := publicOf(m.Type, m.Current)
			if err != nil {
				return fmt.Errorf("material %s/%s: %w", cluster, name, err)
			}
			m.Accepted = []Value{old}
			m.Current, m.Next = *m.Next, nil
		}
	}
	*r = Rotation{Target: r.Target, Materials: r.Materials, Phase: PhaseSwitch, Begun: r.Begun}
	s.raiseTrustOf(r.Target)
	return s.Validate()
}

// RefreshRotation moves a rotation whose switch every node applied to the refresh phase.
func (s *Secrets) RefreshRotation(cluster string) error {
	r, err := s.requirePhase(cluster, PhaseSwitch)
	if err != nil {
		return err
	}
	r.Phase, r.Applied = PhaseRefresh, false
	return s.Validate()
}

// FinishRotation stops accepting the old values of a rotation whose refresh every node applied.
// The node CA's old one stays accepted in the secrets until the rotation ends, so chalkctl reaches
// a node that missed the refresh.
func (s *Secrets) FinishRotation(cluster string) error {
	r, err := s.requirePhase(cluster, PhaseRefresh)
	if err != nil {
		return err
	}
	if r.LateSwitch {
		return errors.New("a node that missed the switch was sent it; the refresh is recorded applied again before the finish")
	}
	if cluster == "" {
		s.Accepted.OSCA = nil
	} else {
		for _, name := range r.Materials {
			s.Clusters[cluster].Materials[name].Accepted = nil
		}
	}
	r.Phase, r.Applied = PhaseFinish, false
	s.raiseTrustOf(r.Target)
	return s.Validate()
}

// EndRotation forgets a rotation whose finish every node applied, and a node CA's old node CA.
func (s *Secrets) EndRotation(cluster string) error {
	r, err := s.requirePhase(cluster, PhaseFinish)
	if err != nil {
		return err
	}
	if cluster == "" {
		s.Rotation = nil
	} else {
		c := s.Clusters[cluster]
		if r.Target == TargetNodeCA {
			c.NodeCA.Accepted = nil
		}
		c.Rotation = nil
	}
	s.raiseTrustOf(r.Target)
	return s.Validate()
}

// OSCABundle is the OS CAs nodes and chalkctl trust: the one that issues, then those accepted.
func (s Secrets) OSCABundle() string {
	return trustBundle(s.OSCA, s.Accepted.OSCA)
}

// CABundle is the Kubernetes CAs trusted, the one that issues first; FrontProxyCABundle,
// EtcdCABundle and KubeletServingCABundle are those of the front-proxy, etcd and kubelet serving
// CAs.
func (k KubernetesSecrets) CABundle() string {
	return trustBundle(k.CA, k.Accepted.CA)
}

func (k KubernetesSecrets) FrontProxyCABundle() string {
	return trustBundle(k.FrontProxyCA, k.Accepted.FrontProxyCA)
}

func (k KubernetesSecrets) EtcdCABundle() string {
	return trustBundle(k.EtcdCA, k.Accepted.EtcdCA)
}

func (k KubernetesSecrets) KubeletServingCABundle() string {
	return trustBundle(k.KubeletServingCA, k.Accepted.KubeletServingCA)
}

// trustBundle is the bundle of a CA that issues and the certificates accepted besides it, the
// issuing one first.
func trustBundle(ca pki.CertKey, accepted []string) string {
	return pki.Bundle(append([]string{ca.Certificate}, accepted...)...)
}

// EncryptionKeys are the keys the API server decrypts with, the one that encrypts first.
func (k KubernetesSecrets) EncryptionKeys() []EncryptionKey {
	return append([]EncryptionKey{{Name: k.EncryptionKeyName, Key: k.EncryptionKey}}, k.Accepted.EncryptionKeys...)
}

// ServiceAccountPublicKeys are the public keys the API server accepts tokens of, the signing
// key's first.
func (k KubernetesSecrets) ServiceAccountPublicKeys() ([]string, error) {
	pub, err := pki.ServiceAccountPublicKey(k.ServiceAccountKey)
	if err != nil {
		return nil, err
	}
	return append([]string{pub}, k.Accepted.ServiceAccountKeys...), nil
}

// validateAccepted checks the accepted OS CAs.
func (s Secrets) validateAccepted() error {
	for i, c := range s.Accepted.OSCA {
		if err := pki.ValidateRoot(c); err != nil {
			return fmt.Errorf("accepted.osCA[%d]: %w", i, err)
		}
	}
	return nil
}

// ValidateAccepted checks what the Kubernetes components accept besides what issues or signs:
// certificates of CAs, P-256 public keys, and encryption keys of the right size under names of
// their own that the API server can tell apart. Without a service-account and an encryption key,
// as in a worker's share, it accepts CA certificates alone.
func (k KubernetesSecrets) ValidateAccepted() error {
	return k.validateAccepted("kubernetes.")
}

func (k KubernetesSecrets) validateAccepted(prefix string) error {
	for _, slot := range k.caSlots() {
		for i, c := range *slot.accepted {
			if err := pki.ValidateRoot(c); err != nil {
				return fmt.Errorf("%s%s.accepted[%d]: %w", prefix, slot.field, i, err)
			}
		}
	}
	if k.ServiceAccountKey == "" && len(k.EncryptionKey) == 0 {
		if len(k.Accepted.ServiceAccountKeys) > 0 || len(k.Accepted.EncryptionKeys) > 0 {
			return fmt.Errorf("%saccepted holds keys without the keys they are accepted besides", prefix)
		}
		return nil
	}
	signing, err := pki.ServiceAccountPublicKey(k.ServiceAccountKey)
	if err != nil {
		return fmt.Errorf("%s%s: %w", prefix, materialServiceAccountKey, err)
	}
	seen := map[string]bool{}
	for i, pub := range append([]string{signing}, k.Accepted.ServiceAccountKeys...) {
		fp, err := pki.PublicKeyFingerprint(pub)
		if err != nil {
			return fmt.Errorf("%s%s.accepted[%d]: %w", prefix, materialServiceAccountKey, i-1, err)
		}
		if seen[fp] {
			return fmt.Errorf("%s%s.accepted repeats a key", prefix, materialServiceAccountKey)
		}
		seen[fp] = true
	}
	names := map[string]bool{}
	for i, key := range k.EncryptionKeys() {
		if err := validKeyName(key.Name); err != nil {
			return fmt.Errorf("the encryption key %d: %w", i, err)
		}
		if names[key.Name] {
			return fmt.Errorf("two encryption keys are named %s; the API server tells them apart by name", key.Name)
		}
		names[key.Name] = true
		if len(key.Key) != EncryptionKeySize {
			return fmt.Errorf("the encryption key %s must be %d bytes", key.Name, EncryptionKeySize)
		}
	}
	return nil
}

// validKeyName checks a name the API server prefixes ciphertexts with,
// k8s:enc:secretbox:v1:<name>:, and that chalkctl prints: no colon, space or control character.
func validKeyName(name string) error {
	if name == "" || strings.ContainsFunc(name, func(r rune) bool { return r == ':' || unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("the name %q is empty or holds a colon, space or control character", name)
	}
	return nil
}
