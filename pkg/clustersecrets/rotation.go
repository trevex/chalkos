package clustersecrets

import (
	"crypto/rand"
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

// RotationKind is what chalkctl rotate rotates, as its argument names it.
type RotationKind string

// What chalkctl rotate rotates.
const (
	RotateOSCA              RotationKind = "os-ca"
	RotateNodeCA            RotationKind = "node-ca"
	RotateKubernetesCA      RotationKind = "kubernetes-ca"
	RotateServiceAccountKey RotationKind = "service-account-key"
	RotateEncryptionKey     RotationKind = "encryption-key"
)

// RotationKinds lists what a secrets file may record a rotation of.
var RotationKinds = []RotationKind{RotateOSCA, RotateNodeCA, RotateKubernetesCA, RotateServiceAccountKey, RotateEncryptionKey}

// Name names what a kind of rotation rotates in prose.
func (k RotationKind) Name() string {
	switch k {
	case RotateOSCA:
		return "OS CA"
	case RotateNodeCA:
		return "node CA"
	case RotateKubernetesCA:
		return "Kubernetes CAs"
	case RotateServiceAccountKey:
		return "service-account key"
	case RotateEncryptionKey:
		return "encryption key"
	}
	return string(k)
}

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

// Rotation records a rotation that runs: what rotates, the phase it reached, and the new values'
// keys until the switch makes them the ones that issue.
type Rotation struct {
	Kind RotationKind `json:"kind"`
	// Cluster is the cluster whose node CA or materials the rotation changes; empty for the OS CA,
	// which every cluster shares.
	Cluster string `json:"cluster,omitempty"`
	Phase   Phase  `json:"phase"`
	// Applied is set once every node confirmed the phase.
	Applied bool `json:"applied,omitempty"`
	// Begun is when the rotation began; with Kind it tells one rotation from the next.
	Begun time.Time `json:"begun,omitzero"`
	// Switched is when every node applied the switch: tokens signed with the old key until then
	// are renewed within an hour of it.
	Switched time.Time `json:"switched,omitzero"`
	// LateSwitch is set in the refresh phase once a node that missed the switch, as one added
	// since, is to be sent it: the refresh recorded applied next moves Switched to then. The
	// finish waits for it.
	LateSwitch bool `json:"lateSwitch,omitempty"`
	// New holds the new CAs with their keys and the new service-account key during the accept
	// phase; their certificates and public keys are among the accepted values meanwhile. A new
	// encryption key is accepted with its key and needs nothing here.
	New *NewValues `json:"new,omitempty"`
}

// String names the rotation and its phase.
func (r Rotation) String() string {
	cluster := ""
	if r.Cluster != "" {
		cluster = ", cluster: " + r.Cluster
	}
	return fmt.Sprintf("clustersecrets.Rotation{kind: %s%s, phase: %s, applied: %v}", r.Kind, cluster, r.Phase, r.Applied)
}

// GoString redacts like String.
func (r Rotation) GoString() string { return r.String() }

// NewValues are the new values of a rotation in its accept phase.
type NewValues struct {
	OSCA *pki.CertKey `json:"osCA,omitempty"`
	// NodeCAs are the clusters' node CAs signed by the new OS CA, by cluster, with the keys they
	// hold: certificates they issued stay valid under the new OS CA.
	NodeCAs map[string]*pki.CertKey `json:"nodeCAs,omitempty"`
	// NodeCA is the new node CA of the rotation's cluster.
	NodeCA            *pki.CertKey `json:"nodeCA,omitempty"`
	CA                *pki.CertKey `json:"ca,omitempty"`
	FrontProxyCA      *pki.CertKey `json:"frontProxyCA,omitempty"`
	EtcdCA            *pki.CertKey `json:"etcdCA,omitempty"`
	KubeletServingCA  *pki.CertKey `json:"kubeletServingCA,omitempty"`
	ServiceAccountKey string       `json:"serviceAccountKey,omitempty"`
}

// String never prints a key.
func (n NewValues) String() string { return "clustersecrets.NewValues{redacted}" }

// GoString redacts like String.
func (n NewValues) GoString() string { return n.String() }

// onlyOf reports whether the new values hold nothing but values of kind. The OS CA's hold the
// node CAs it signs anew too.
func (n NewValues) onlyOf(kind RotationKind) bool {
	of := map[RotationKind]bool{
		RotateOSCA:              n.OSCA != nil || n.NodeCAs != nil,
		RotateNodeCA:            n.NodeCA != nil,
		RotateKubernetesCA:      n.CA != nil || n.FrontProxyCA != nil || n.EtcdCA != nil || n.KubeletServingCA != nil,
		RotateServiceAccountKey: n.ServiceAccountKey != "",
	}
	for k, set := range of {
		if set && k != kind {
			return false
		}
	}
	return true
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

// cas lists every CA of the secrets file, also those accepted and new, for RequireDistinctCAs:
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
	for _, cluster := range s.ClusterNames() {
		c := s.Clusters[cluster]
		cas = append(cas, pki.NamedCA{Name: "clusters." + cluster + ".nodeCA", CA: c.NodeCA.Current.CertKey()})
		var acceptedNodeCAs []string
		for _, a := range c.NodeCA.Accepted {
			acceptedNodeCAs = append(acceptedNodeCAs, a.Certificate)
		}
		add("clusters."+cluster+".nodeCA.accepted", acceptedNodeCAs)
		for _, name := range slices.Sorted(maps.Keys(c.Materials)) {
			m := c.Materials[name]
			if m == nil || m.Type != materials.X509CA {
				continue
			}
			path := "clusters." + cluster + ".materials." + name
			cas = append(cas, pki.NamedCA{Name: path, CA: m.Current.CertKey()})
			var accepted []string
			for _, a := range m.Accepted {
				accepted = append(accepted, a.Certificate)
			}
			add(path+".accepted", accepted)
		}
	}
	return cas
}

// validateRotation checks that a running rotation is one chalkctl recorded: a known kind and
// phase, the new values in the accept phase only, each one accepted meanwhile, and old values
// accepted for no other kind.
func (s Secrets) validateRotation() error {
	r := s.Rotation
	if r == nil {
		if other := s.acceptingOtherThan("", ""); other != "" {
			return fmt.Errorf("the secrets file accepts old values of the %s, but no rotation runs", other)
		}
		return nil
	}
	if !slices.Contains(RotationKinds, r.Kind) {
		return fmt.Errorf("rotation: unknown kind %q", r.Kind)
	}
	if !slices.Contains(phases, r.Phase) {
		return fmt.Errorf("rotation: unknown phase %q", r.Phase)
	}
	switch {
	case r.Kind.flavors():
		if _, err := s.KubernetesOf(r.Cluster); err != nil {
			return fmt.Errorf("rotation: %w", err)
		}
	case r.Kind == RotateNodeCA:
		if _, err := s.ClusterOf(r.Cluster); err != nil {
			return fmt.Errorf("rotation: %w", err)
		}
	case r.Cluster != "":
		return fmt.Errorf("rotation: the %s rotates for every cluster, but the rotation names the cluster %s", r.Kind.Name(), r.Cluster)
	}
	if other := s.acceptingOtherThan(r.Kind, r.Cluster); other != "" {
		return fmt.Errorf("the secrets file accepts old values of the %s, but the rotation is of the %s", other, r.Kind.Name())
	}
	switch {
	case r.Kind == RotateEncryptionKey && r.New != nil:
		return errors.New("rotation: a new encryption key is accepted, not held apart")
	case r.Kind != RotateEncryptionKey && (r.Phase == PhaseAccept) != (r.New != nil):
		return errors.New("rotation: new values belong to the accept phase only")
	case r.New != nil && !r.New.onlyOf(r.Kind):
		return fmt.Errorf("rotation: the new values hold values of another kind than the %s", r.Kind.Name())
	}

	if (r.Phase == PhaseSwitch && r.Applied || r.Phase == PhaseRefresh) && r.Switched.IsZero() {
		return errors.New("rotation: the switch has no time")
	}
	if r.LateSwitch && r.Phase != PhaseRefresh {
		return errors.New("rotation: a late switch outside the refresh phase")
	}
	accepted := s.acceptedOf(r.Kind)
	// A node CA's finish still accepts the old node CA, so chalkctl reaches a node that missed the
	// refresh and gives it a certificate of the new one before the node trusts that one alone.
	if r.Phase == PhaseFinish && r.Kind != RotateNodeCA {
		if accepted > 0 {
			return errors.New("rotation: the finish accepts old values")
		}
		return nil
	}
	// chalkctl accepts exactly one value besides each issuing one: the new value before the
	// switch, the old one after it.
	for _, n := range s.acceptedCounts(r.Kind) {
		if n != 1 {
			return fmt.Errorf("rotation: the %s phase accepts %d values besides one that issues; a rotation accepts exactly one", r.Phase, n)
		}
	}
	if r.Phase != PhaseAccept {
		return nil
	}
	n := r.New
	switch r.Kind {
	case RotateOSCA:
		if n.OSCA == nil {
			return errors.New("rotation: the new OS CA is missing")
		}
		if err := pki.ValidateCA(*n.OSCA); err != nil {
			return fmt.Errorf("rotation.new.osCA: %w", err)
		}
		if err := s.validateResigned(n); err != nil {
			return err
		}
		return requireAccepted("rotation.new.osCA", n.OSCA.Certificate, s.Accepted.OSCA)
	case RotateNodeCA:
		if n.NodeCA == nil {
			return errors.New("rotation: the new node CA is missing")
		}
		if err := pki.ValidateNodeCA(*n.NodeCA, s.OSCA.Certificate); err != nil {
			return fmt.Errorf("rotation.new.nodeCA: %w", err)
		}
		if err := nodeCANames(n.NodeCA.Certificate, r.Cluster); err != nil {
			return fmt.Errorf("rotation.new.nodeCA: %w", err)
		}
		var accepted []string
		for _, a := range s.Clusters[r.Cluster].NodeCA.Accepted {
			accepted = append(accepted, a.Certificate)
		}
		return requireAccepted("rotation.new.nodeCA", n.NodeCA.Certificate, accepted)
	case RotateKubernetesCA:
		k, err := s.KubernetesOf(r.Cluster)
		if err != nil {
			return err
		}
		for _, slot := range k.caSlots() {
			ca := *slot.new(n)
			if ca == nil {
				return fmt.Errorf("rotation.new.%s is missing", slot.field)
			}
			if err := pki.ValidateCA(*ca); err != nil {
				return fmt.Errorf("rotation.new.%s: %w", slot.field, err)
			}
			if err := requireAccepted("rotation.new."+slot.field, ca.Certificate, *slot.accepted); err != nil {
				return err
			}
		}
	case RotateServiceAccountKey:
		pub, err := pki.ServiceAccountPublicKey(n.ServiceAccountKey)
		if err != nil {
			return fmt.Errorf("rotation.new.serviceAccountKey: %w", err)
		}
		k, err := s.KubernetesOf(r.Cluster)
		if err != nil {
			return err
		}
		return requireAccepted("rotation.new.serviceAccountKey", pub, k.Accepted.ServiceAccountKeys)
	}
	return nil
}

// validateResigned checks the node CAs a new OS CA signs anew: one for every cluster, each the
// cluster's node CA with its subject and key under the new OS CA.
func (s Secrets) validateResigned(n *NewValues) error {
	if len(n.NodeCAs) != len(s.Clusters) {
		return fmt.Errorf("rotation.new.nodeCAs holds %d node CAs for %d clusters", len(n.NodeCAs), len(s.Clusters))
	}
	for _, name := range s.ClusterNames() {
		path := "rotation.new.nodeCAs." + name
		resigned := n.NodeCAs[name]
		if resigned == nil {
			return fmt.Errorf("%s is missing", path)
		}
		if err := pki.ValidateNodeCA(*resigned, n.OSCA.Certificate); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if resigned.Key != s.Clusters[name].NodeCA.Current.Key {
			return fmt.Errorf("%s: the key is not the cluster's node CA's", path)
		}
		if err := nodeCANames(resigned.Certificate, name); err != nil {
			return fmt.Errorf("%s: %w", path, err)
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

// flavors reports whether the kind rotates a flavor's materials of one cluster.
func (k RotationKind) flavors() bool {
	return k == RotateKubernetesCA || k == RotateServiceAccountKey || k == RotateEncryptionKey
}

// rotationOf is the kind of rotation that rotates a Kubernetes material, "" for another.
func rotationOf(material string) RotationKind {
	switch material {
	case materialCA, materialFrontProxyCA, materialEtcdCA, materialKubeletServingCA:
		return RotateKubernetesCA
	case materialServiceAccountKey:
		return RotateServiceAccountKey
	case materialEncryptionKey:
		return RotateEncryptionKey
	}
	return ""
}

// acceptedOf counts the values accepted besides the issuing one for the rotation's kind.
func (s Secrets) acceptedOf(kind RotationKind) int {
	total := 0
	for _, n := range s.acceptedCounts(kind) {
		total += n
	}
	return total
}

// acceptedCounts counts the values accepted besides each issuing one of a kind, of the running
// rotation's cluster for a flavor's kind: one count per CA or key that rotates.
func (s Secrets) acceptedCounts(kind RotationKind) []int {
	if kind == RotateOSCA {
		return []int{len(s.Accepted.OSCA)}
	}
	if kind == RotateNodeCA && s.Rotation != nil {
		if c, ok := s.Clusters[s.Rotation.Cluster]; ok && c != nil {
			return []int{len(c.NodeCA.Accepted)}
		}
		return nil
	}
	if !kind.flavors() || s.Rotation == nil {
		return nil
	}
	k, err := s.KubernetesOf(s.Rotation.Cluster)
	if err != nil {
		return nil
	}
	switch kind {
	case RotateKubernetesCA:
		var counts []int
		for _, slot := range k.caSlots() {
			counts = append(counts, len(*slot.accepted))
		}
		return counts
	case RotateServiceAccountKey:
		return []int{len(k.Accepted.ServiceAccountKeys)}
	case RotateEncryptionKey:
		return []int{len(k.Accepted.EncryptionKeys)}
	}
	return nil
}

// acceptingOtherThan names what accepts old values other than the rotation of kind of cluster,
// "" when nothing does: the OS CA, or a material of a cluster.
func (s Secrets) acceptingOtherThan(kind RotationKind, cluster string) string {
	if kind != RotateOSCA && len(s.Accepted.OSCA) > 0 {
		return RotateOSCA.Name()
	}
	for _, name := range s.ClusterNames() {
		c := s.Clusters[name]
		if len(c.NodeCA.Accepted) > 0 && (kind != RotateNodeCA || name != cluster) {
			return RotateNodeCA.Name() + " of cluster " + name
		}
		for _, m := range slices.Sorted(maps.Keys(c.Materials)) {
			if c.Materials[m] == nil || len(c.Materials[m].Accepted) == 0 {
				continue
			}
			of := ""
			if c.Flavor == flavorKubernetes {
				of = string(rotationOf(m))
			}
			if of != "" && RotationKind(of) == kind && name == cluster {
				continue
			}
			if of != "" {
				return RotationKind(of).Name() + " of cluster " + name
			}
			return "material " + m + " of cluster " + name
		}
	}
	return ""
}

// ErrRotationRuns means a rotation runs already; one rotation runs at a time.
type ErrRotationRuns struct {
	Kind  RotationKind
	Phase Phase
	// Cluster is the cluster whose node CA or materials rotate; empty for the OS CA.
	Cluster string
}

func (e *ErrRotationRuns) Error() string {
	return fmt.Sprintf("a rotation of the %s runs, in its %s phase; continue it with chalkctl rotate %s --resume or --finish", e.Kind.Name(), e.Phase, RotationArgument(e.Kind, e.Cluster))
}

// RotationArgument is how chalkctl rotate names a rotation: <cluster>/node-ca for a cluster's
// node CA, the kind alone for the others, whose cluster --cluster names.
func RotationArgument(kind RotationKind, cluster string) string {
	if kind == RotateNodeCA && cluster != "" {
		return cluster + "/" + string(kind)
	}
	return string(kind)
}

// BeginRotation starts rotating kind: it creates the new value and accepts it besides the one
// that issues, in the accept phase. A flavor's kind rotates the materials of the cluster, which
// is a Kubernetes cluster, and the node CA's the cluster's node CA; the OS CA rotates for every
// cluster and names none.
func (s *Secrets) BeginRotation(kind RotationKind, cluster string, now time.Time) error {
	if r := s.Rotation; r != nil {
		return &ErrRotationRuns{Kind: r.Kind, Phase: r.Phase, Cluster: r.Cluster}
	}
	if !slices.Contains(RotationKinds, kind) {
		return fmt.Errorf("unknown rotation %q", kind)
	}
	var k KubernetesSecrets
	if kind.flavors() {
		c, err := s.ClusterOf(cluster)
		if err != nil {
			return err
		}
		if c.Flavor != flavorKubernetes {
			flavor := "the flavor " + c.Flavor
			if c.Flavor == "" {
				flavor = "no flavor"
			}
			return fmt.Errorf("cluster %s has %s; %s rotates a Kubernetes cluster's %s", cluster, flavor, kind, kubernetesWhat(kind))
		}
		if k, err = s.KubernetesOf(cluster); err != nil {
			return err
		}
	} else if kind == RotateNodeCA {
		if cluster == "" {
			return errors.New("node-ca rotates the node CA of one cluster; name the cluster")
		}
		if _, err := s.ClusterOf(cluster); err != nil {
			return err
		}
	} else if cluster != "" {
		return fmt.Errorf("%s rotates the %s of every cluster; name no cluster", kind, kind.Name())
	}
	s.own()
	n := &NewValues{}
	switch kind {
	case RotateOSCA:
		root, err := pki.NewOSCA(now)
		if err != nil {
			return err
		}
		n.OSCA = &root
		for _, name := range s.ClusterNames() {
			resigned, err := pki.ResignNodeCA(root, s.Clusters[name].NodeCA.Current.CertKey(), now)
			if err != nil {
				return fmt.Errorf("cluster %s: %w", name, err)
			}
			if n.NodeCAs == nil {
				n.NodeCAs = map[string]*pki.CertKey{}
			}
			n.NodeCAs[name] = &resigned
		}
		s.Accepted.OSCA = append(s.Accepted.OSCA, root.Certificate)
	case RotateNodeCA:
		nodeCA, err := pki.NewNodeCA(s.OSCA, cluster, now)
		if err != nil {
			return err
		}
		n.NodeCA = &nodeCA
		c := s.Clusters[cluster]
		c.NodeCA.Accepted = append(c.NodeCA.Accepted, Value{Certificate: nodeCA.Certificate})
	case RotateKubernetesCA:
		for _, slot := range k.caSlots() {
			created, err := renewCA(*slot.ca, now)
			if err != nil {
				return fmt.Errorf("%s: %w", slot.field, err)
			}
			*slot.new(n) = &created
			*slot.accepted = append(*slot.accepted, created.Certificate)
		}
	case RotateServiceAccountKey:
		var err error
		if n.ServiceAccountKey, err = newSigningKey("ecdsa-p256"); err != nil {
			return err
		}
		pub, err := pki.ServiceAccountPublicKey(n.ServiceAccountKey)
		if err != nil {
			return err
		}
		k.Accepted.ServiceAccountKeys = append(k.Accepted.ServiceAccountKeys, pub)
	case RotateEncryptionKey:
		key := make([]byte, EncryptionKeySize)
		if _, err := rand.Read(key); err != nil {
			return err
		}
		// A name of its own for every key: ciphertexts carry it, and one under a name used before
		// would be tried with the wrong key.
		name := "chalkos-" + now.UTC().Format("20060102t150405z")
		for i := 2; slices.ContainsFunc(k.EncryptionKeys(), func(e EncryptionKey) bool { return e.Name == name }); i++ {
			name = fmt.Sprintf("chalkos-%s-%d", now.UTC().Format("20060102t150405z"), i)
		}
		k.Accepted.EncryptionKeys = append(k.Accepted.EncryptionKeys, EncryptionKey{Name: name, Key: key})
		n = nil
	}
	if kind.flavors() {
		if err := s.SetKubernetes(cluster, k); err != nil {
			return err
		}
	}
	s.Rotation = &Rotation{Kind: kind, Cluster: cluster, Phase: PhaseAccept, Begun: now.UTC(), New: n}
	return s.Validate()
}

// kubernetesWhat names what a Kubernetes rotation rotates, in prose.
func kubernetesWhat(kind RotationKind) string {
	if kind == RotateKubernetesCA {
		return "CAs"
	}
	return kind.Name()
}

// renewCA creates a CA in place of ca: the same subject and lifetime, a new key.
func renewCA(ca pki.CertKey, now time.Time) (pki.CertKey, error) {
	cert, err := pki.ParseCertificate([]byte(ca.Certificate))
	if err != nil {
		return pki.CertKey{}, err
	}
	return pki.NewCAFor(cert.Subject.CommonName, cert.Subject.Organization, cert.NotAfter.Sub(pki.IssuedAt(cert)), now)
}

// requirePhase refuses the next phase until every node applied phase.
func (s *Secrets) requirePhase(phase Phase) error {
	r := s.Rotation
	if r == nil {
		return errors.New("no rotation runs")
	}
	if r.Phase != phase || !r.Applied {
		state := "not applied on every node yet"
		if r.Applied {
			state = "applied"
		}
		return fmt.Errorf("the rotation of the %s is in its %s phase, %s; the next phase follows the %s phase applied on every node", r.Kind.Name(), r.Phase, state, phase)
	}
	return nil
}

// RecordApplied records that every node applied the phase the rotation is in, at now. The switch
// keeps the time: tokens signed with the old service-account key expire within the cluster's
// token lifetime of it, and some control planes signed with the old key until every node applied
// it. So does a refresh after MarkLateSwitch.
func (s *Secrets) RecordApplied(now time.Time) error {
	r := s.Rotation
	if r == nil {
		return errors.New("no rotation runs")
	}
	r.Applied = true
	if r.Phase == PhaseSwitch || r.LateSwitch {
		r.Switched = now.UTC()
	}
	r.LateSwitch = false
	return s.Validate()
}

// MarkLateSwitch records, in the refresh phase, that a node that missed the switch is to be sent it,
// before it is: the refresh recorded applied next moves Switched to then, so it stays when every
// node last applied the switch, whatever forgets the delivery in between.
func (s *Secrets) MarkLateSwitch() error {
	if r := s.Rotation; r == nil || r.Phase != PhaseRefresh {
		return errors.New("no rotation is in its refresh phase")
	}
	s.Rotation.LateSwitch = true
	return s.Validate()
}

// acceptedEverywhere returns the new values of a rotation of kind once every node accepts them,
// else nil.
func (s Secrets) acceptedEverywhere(kind RotationKind) *NewValues {
	if r := s.Rotation; r != nil && r.Kind == kind && r.Phase == PhaseAccept && r.Applied && r.New != nil {
		return r.New
	}
	return nil
}

// ClientCA is the OS CA client files are issued from: the new one once every node accepts it, so
// a client file issued during the rotation keeps working after its finish, else the issuing one.
func (s Secrets) ClientCA() pki.CertKey {
	if n := s.acceptedEverywhere(RotateOSCA); n != nil && n.OSCA != nil {
		return *n.OSCA
	}
	return s.OSCA
}

// KubeconfigCA is the Kubernetes CA of the cluster kubeconfigs' client certificates are issued
// from, chosen as ClientCA chooses the OS CA.
func (s Secrets) KubeconfigCA(cluster string) (pki.CertKey, error) {
	k, err := s.KubernetesOf(cluster)
	if err != nil {
		return pki.CertKey{}, err
	}
	if n := s.acceptedEverywhere(RotateKubernetesCA); n != nil && n.CA != nil && s.Rotation.Cluster == cluster {
		return *n.CA, nil
	}
	return k.CA, nil
}

// SwitchRotation makes the new value the one that issues or signs and accepts the old one in its
// place.
func (s *Secrets) SwitchRotation() error {
	if err := s.requirePhase(PhaseAccept); err != nil {
		return err
	}
	r := s.Rotation
	var k KubernetesSecrets
	if r.Kind.flavors() {
		var err error
		if k, err = s.KubernetesOf(r.Cluster); err != nil {
			return err
		}
	}
	switch r.Kind {
	case RotateOSCA:
		s.Accepted.OSCA = []string{s.OSCA.Certificate}
		s.OSCA = *r.New.OSCA
		for name, resigned := range r.New.NodeCAs {
			s.SetNodeCA(name, *resigned)
		}
	case RotateNodeCA:
		s.own()
		c := s.Clusters[r.Cluster]
		old := c.NodeCA.Current.Certificate
		c.NodeCA = nodeCAMaterial(*r.New.NodeCA)
		c.NodeCA.Accepted = []Value{{Certificate: old}}
	case RotateKubernetesCA:
		for _, slot := range k.caSlots() {
			*slot.accepted = []string{slot.ca.Certificate}
			*slot.ca = **slot.new(r.New)
		}
	case RotateServiceAccountKey:
		old, err := pki.ServiceAccountPublicKey(k.ServiceAccountKey)
		if err != nil {
			return err
		}
		k.ServiceAccountKey, k.Accepted.ServiceAccountKeys = r.New.ServiceAccountKey, []string{old}
	case RotateEncryptionKey:
		if len(k.Accepted.EncryptionKeys) != 1 {
			return errors.New("the rotation of the encryption key accepts no single new key")
		}
		next := k.Accepted.EncryptionKeys[0]
		k.Accepted.EncryptionKeys = []EncryptionKey{{Name: k.EncryptionKeyName, Key: k.EncryptionKey}}
		k.EncryptionKey, k.EncryptionKeyName = next.Key, next.Name
	}
	if r.Kind.flavors() {
		if err := s.SetKubernetes(r.Cluster, k); err != nil {
			return err
		}
	}
	s.Rotation = &Rotation{Kind: r.Kind, Cluster: r.Cluster, Phase: PhaseSwitch, Begun: r.Begun}
	return s.Validate()
}

// RefreshRotation moves a rotation whose switch every node applied to the refresh phase.
func (s *Secrets) RefreshRotation() error {
	if err := s.requirePhase(PhaseSwitch); err != nil {
		return err
	}
	s.Rotation.Phase, s.Rotation.Applied = PhaseRefresh, false
	return s.Validate()
}

// FinishRotation stops accepting the old value of a rotation whose refresh every node applied.
func (s *Secrets) FinishRotation() error {
	if err := s.requirePhase(PhaseRefresh); err != nil {
		return err
	}
	if s.Rotation.LateSwitch {
		return errors.New("a node that missed the switch was sent it; the refresh is recorded applied again before the finish")
	}
	r := s.Rotation
	var k KubernetesSecrets
	if r.Kind.flavors() {
		var err error
		if k, err = s.KubernetesOf(r.Cluster); err != nil {
			return err
		}
	}
	switch r.Kind {
	case RotateOSCA:
		s.Accepted.OSCA = nil
	case RotateKubernetesCA:
		for _, slot := range k.caSlots() {
			*slot.accepted = nil
		}
	case RotateServiceAccountKey:
		k.Accepted.ServiceAccountKeys = nil
	case RotateEncryptionKey:
		k.Accepted.EncryptionKeys = nil
	}
	if r.Kind.flavors() {
		if err := s.SetKubernetes(r.Cluster, k); err != nil {
			return err
		}
	}
	s.Rotation.Phase, s.Rotation.Applied = PhaseFinish, false
	return s.Validate()
}

// EndRotation forgets a rotation whose finish every node applied, and a node CA's old node CA.
func (s *Secrets) EndRotation() error {
	if err := s.requirePhase(PhaseFinish); err != nil {
		return err
	}
	if s.Rotation.Kind == RotateNodeCA {
		s.own()
		s.Clusters[s.Rotation.Cluster].NodeCA.Accepted = nil
	}
	s.Rotation = nil
	return s.Validate()
}
