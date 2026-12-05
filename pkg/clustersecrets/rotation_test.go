package clustersecrets

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/pki"
)

// roundTrip encodes the secrets and reads them back, as chalkctl does between two phases.
func roundTrip(t *testing.T, s Secrets) Secrets {
	t.Helper()
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	read, err := Read(data, noIdentities)
	if err != nil {
		t.Fatal(err)
	}
	return read
}

// trusted is what each kind's bundle holds, as fingerprints of certificates and public keys and
// names of encryption keys, the issuing value first.
func trusted(t *testing.T, s Secrets, kind RotationKind) []string {
	t.Helper()
	k := kube(t, s)
	var out []string
	certs := func(bundles ...string) {
		for _, b := range bundles {
			fps, err := pki.Fingerprints(b)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, fps...)
		}
	}
	switch kind {
	case RotateOSCA:
		certs(s.OSCABundle())
	case RotateNodeCA:
		bundle, err := s.NodeCABundle("lab")
		if err != nil {
			t.Fatal(err)
		}
		certs(bundle)
	case RotateKubernetesCA:
		certs(k.CABundle(), k.FrontProxyCABundle(), k.EtcdCABundle(), k.KubeletServingCABundle())
	case RotateServiceAccountKey:
		pubs, err := k.ServiceAccountPublicKeys()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range pubs {
			fp, err := pki.PublicKeyFingerprint(p)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, fp)
		}
	case RotateEncryptionKey:
		for _, key := range k.EncryptionKeys() {
			out = append(out, key.Name)
		}
	}
	return out
}

// TestRotationPhases runs each kind's phases on the secrets file: accept adds the new value
// after the issuing one, switch makes it the issuing one and accepts the old one, finish drops
// the old one, and nothing else in the file changes.
func TestRotationPhases(t *testing.T) {
	for _, kind := range RotationKinds {
		t.Run(string(kind), func(t *testing.T) {
			s := generate(t)
			before := trusted(t, s, kind)
			if len(before) == 0 || (kind != RotateKubernetesCA && len(before) != 1) {
				t.Fatalf("trusted before: %v", before)
			}
			others := map[RotationKind][]string{}
			for _, k := range RotationKinds {
				if k != kind {
					others[k] = trusted(t, s, k)
				}
			}
			if err := s.BeginRotation(kind, clusterOf(kind), now); err != nil {
				t.Fatal(err)
			}
			s = roundTrip(t, s)
			if s.Rotation.Cluster != clusterOf(kind) {
				t.Errorf("the rotation's cluster is %q, want %q", s.Rotation.Cluster, clusterOf(kind))
			}
			accepting := trusted(t, s, kind)
			old := len(before)
			if len(accepting) != 2*old || !slices.Equal(accepting[:old], firstOfEach(before, kind)) && kind != RotateKubernetesCA {
				t.Fatalf("trusted while accepting: %v, want %v followed by the new values", accepting, before)
			}
			if s.Rotation.Phase != PhaseAccept || s.Rotation.Applied {
				t.Fatalf("rotation %v, want the accept phase, not applied", s.Rotation)
			}
			// The issuing values change only at the switch.
			if !slices.Equal(firstOfEach(accepting, kind), firstOfEach(before, kind)) {
				t.Errorf("the accept phase changed the issuing value")
			}
			if err := s.SwitchRotation(); err == nil {
				t.Fatal("switched before every node applied the accept phase")
			}
			if err := s.RecordApplied(now); err != nil {
				t.Fatal(err)
			}
			if err := s.SwitchRotation(); err != nil {
				t.Fatal(err)
			}
			s = roundTrip(t, s)
			switched := trusted(t, s, kind)
			if !sameSet(switched, accepting) || slices.Equal(firstOfEach(switched, kind), firstOfEach(before, kind)) {
				t.Errorf("trusted after the switch: %v, want the same values as %v with the new one issuing", switched, accepting)
			}
			if !s.Rotation.Switched.IsZero() || s.Rotation.New != nil {
				t.Errorf("rotation after the switch: switched %v, new values %v", s.Rotation.Switched, s.Rotation.New)
			}
			if err := s.FinishRotation(); err == nil {
				t.Fatal("finished before the refresh")
			}
			// The switch counts from when every node applied it.
			later := now.Add(time.Minute)
			if err := s.RecordApplied(later); err != nil {
				t.Fatal(err)
			}
			if !s.Rotation.Switched.Equal(later) {
				t.Errorf("the switch applied at %v is recorded at %v", later, s.Rotation.Switched)
			}
			if err := s.RefreshRotation(); err != nil {
				t.Fatal(err)
			}
			if err := s.FinishRotation(); err == nil {
				t.Fatal("finished before every node applied the refresh")
			}
			if err := s.RecordApplied(later.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if !s.Rotation.Switched.Equal(later) {
				t.Errorf("the refresh applied moved the switch to %v", s.Rotation.Switched)
			}
			// A node that is sent the switch only in the refresh moves it: the finish waits until
			// the refresh is recorded applied again.
			if err := s.MarkLateSwitch(); err != nil {
				t.Fatal(err)
			}
			s = roundTrip(t, s)
			if err := s.FinishRotation(); err == nil {
				t.Fatal("finished while a late switch was not recorded")
			}
			if err := s.RecordApplied(later.Add(2 * time.Hour)); err != nil || !s.Rotation.Switched.Equal(later.Add(2*time.Hour)) || s.Rotation.LateSwitch {
				t.Errorf("the refresh applied after a late switch: %v; switched at %v, late %v", err, s.Rotation.Switched, s.Rotation.LateSwitch)
			}
			if err := s.FinishRotation(); err != nil {
				t.Fatal(err)
			}
			if err := s.MarkLateSwitch(); err == nil {
				t.Error("marked a late switch at the finish")
			}
			s = roundTrip(t, s)
			finished := trusted(t, s, kind)
			// A node CA's finish still accepts the old one, so a node that missed the refresh is
			// reached; the end drops it.
			if kind == RotateNodeCA {
				finished = finished[:1]
			}
			if !slices.Equal(finished, firstOfEach(switched, kind)) {
				t.Errorf("trusted after the finish: %v, want only the new values %v", finished, firstOfEach(switched, kind))
			}
			if err := s.EndRotation(); err == nil {
				t.Fatal("ended before every node applied the finish")
			}
			s.Rotation.Applied = true
			if err := s.EndRotation(); err != nil {
				t.Fatal(err)
			}
			s = roundTrip(t, s)
			if s.Rotation != nil || !slices.Equal(trusted(t, s, kind), finished) {
				t.Errorf("after the rotation: %v, trusted %v", s.Rotation, trusted(t, s, kind))
			}
			for k, want := range others {
				// The OS CA's rotation signs the node CA anew, with its key.
				if kind == RotateOSCA && k == RotateNodeCA {
					continue
				}
				if got := trusted(t, s, k); !slices.Equal(got, want) {
					t.Errorf("rotating the %s changed the %s: %v, want %v", kind, k, got, want)
				}
			}
		})
	}
}

// clusterOf is the cluster a rotation of kind names: lab for the Kubernetes kinds, none for the
// others.
func clusterOf(kind RotationKind) string {
	if kind.flavors() || kind == RotateNodeCA {
		return "lab"
	}
	return ""
}

// TestRotationChangesItsClusterAlone rotates the Kubernetes materials of one cluster and leaves
// another Kubernetes cluster's as they are.
func TestRotationChangesItsClusterAlone(t *testing.T) {
	for _, kind := range []RotationKind{RotateKubernetesCA, RotateServiceAccountKey, RotateEncryptionKey} {
		t.Run(string(kind), func(t *testing.T) {
			s := generate(t)
			addDeclared(t, &s, "edge", "kubernetes", kubernetesDeclarations())
			edge, err := json.Marshal(s.Clusters["edge"])
			if err != nil {
				t.Fatal(err)
			}
			lab, err := json.Marshal(s.Clusters["lab"])
			if err != nil {
				t.Fatal(err)
			}
			if err := s.BeginRotation(kind, "lab", now); err != nil {
				t.Fatal(err)
			}
			s.Rotation.Applied = true
			if err := s.SwitchRotation(); err != nil {
				t.Fatal(err)
			}
			after, _ := json.Marshal(s.Clusters["edge"])
			if string(after) != string(edge) {
				t.Error("rotating lab changed edge")
			}
			if after, _ := json.Marshal(s.Clusters["lab"]); string(after) == string(lab) {
				t.Error("rotating lab left it as it was")
			}
		})
	}
}

func TestBeginRotationNeedsAKubernetesCluster(t *testing.T) {
	s := generate(t)
	if err := s.AddCluster("edge", "router", now); err != nil {
		t.Fatal(err)
	}
	err := s.BeginRotation(RotateKubernetesCA, "edge", now)
	if want := "cluster edge has the flavor router; kubernetes-ca rotates a Kubernetes cluster's CAs"; err == nil || err.Error() != want {
		t.Errorf("BeginRotation = %v, want %q", err, want)
	}
	if err := s.BeginRotation(RotateEncryptionKey, "nope", now); err == nil || !strings.Contains(err.Error(), "holds no cluster nope") {
		t.Errorf("BeginRotation of a cluster the file lacks = %v", err)
	}
	if err := s.BeginRotation(RotateOSCA, "lab", now); err == nil {
		t.Error("a rotation of the OS CA named a cluster")
	}
	if s.Rotation != nil {
		t.Errorf("a refused rotation is recorded: %v", s.Rotation)
	}
}

// TestKubernetesCARotationKeepsTheSubjects creates the new CAs with the subjects and lifetimes of
// those they replace.
func TestKubernetesCARotationKeepsTheSubjects(t *testing.T) {
	s := generate(t)
	before := kube(t, s)
	later := now.Add(24 * time.Hour)
	if err := s.BeginRotation(RotateKubernetesCA, "lab", later); err != nil {
		t.Fatal(err)
	}
	old, _, _ := before.EtcdCA.Parse()
	created, _, err := s.Rotation.New.EtcdCA.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if created.Subject.CommonName != "etcd-ca" || created.NotAfter.Sub(later) != old.NotAfter.Sub(now) {
		t.Errorf("the new etcd CA is %s until %s, want etcd-ca for as long as the old one", created.Subject, created.NotAfter)
	}
}

// TestRotateNodeCAOfOneCluster runs the node CA's phases on lab: the new node CA is accepted
// besides the old one until the switch makes it the one that issues, and edge's stays.
func TestRotateNodeCAOfOneCluster(t *testing.T) {
	s := generate(t)
	if err := s.AddCluster("edge", "router", now); err != nil {
		t.Fatal(err)
	}
	before, err := s.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.BeginRotation(RotateNodeCA, "", now); err == nil {
		t.Error("a node CA's rotation began without its cluster")
	}
	if err := s.BeginRotation(RotateNodeCA, "lab", now); err != nil {
		t.Fatal(err)
	}
	s = roundTrip(t, s)
	n := s.Rotation.New
	if n == nil || n.NodeCA == nil || n.OSCA != nil || labNodeCA(t, s) != labNodeCA(t, before) || len(s.Accepted.OSCA) != 0 {
		t.Fatalf("after the start: new %v, node CA changed %v", n, labNodeCA(t, s) != labNodeCA(t, before))
	}
	if s.Rotation.Cluster != "lab" {
		t.Errorf("the rotation's cluster is %q", s.Rotation.Cluster)
	}
	if err := pki.ValidateNodeCA(*n.NodeCA, s.OSCA.Certificate); err != nil {
		t.Errorf("the new node CA: %v", err)
	}
	next := *n.NodeCA
	if err := s.SwitchRotation(); err == nil {
		t.Fatal("switched before every node applied the accept phase")
	}
	for _, step := range []func() error{func() error { return s.RecordApplied(now) }, s.SwitchRotation} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	s = roundTrip(t, s)
	if labNodeCA(t, s) != next || s.Rotation.New != nil {
		t.Fatalf("after the switch: node CA is the new one %v, new values %v", labNodeCA(t, s) == next, s.Rotation.New)
	}
	if acc := s.Clusters["lab"].NodeCA.Accepted; len(acc) != 1 || acc[0].Certificate != labNodeCA(t, before).Certificate {
		t.Errorf("after the switch lab accepts %v, want the old node CA", acc)
	}
	for _, step := range []func() error{
		func() error { return s.RecordApplied(now) }, s.RefreshRotation,
		func() error { return s.RecordApplied(now) }, s.FinishRotation,
		func() error { return s.RecordApplied(now) }, s.EndRotation,
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	s = roundTrip(t, s)
	if s.Rotation != nil || s.OSCA != before.OSCA || kube(t, s).CA != kube(t, before).CA || labNodeCA(t, s) != next || len(s.Clusters["lab"].NodeCA.Accepted) != 0 {
		t.Errorf("after the rotation: %v", s.Rotation)
	}
	if s.Clusters["edge"].NodeCA.Current.CertKey() != before.Clusters["edge"].NodeCA.Current.CertKey() {
		t.Error("rotating lab's node CA changed edge's")
	}
}

// firstOfEach returns the issuing values: for the Kubernetes CAs the first of each of the four
// bundles, which hold the same number of values; for the others the first.
func firstOfEach(values []string, kind RotationKind) []string {
	if kind != RotateKubernetesCA {
		return values[:1]
	}
	n := len(values) / 4
	return []string{values[0], values[n], values[2*n], values[3*n]}
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// TestRotateOSCAResignsEveryNodeCA checks that the new OS CA signs every cluster's node CA anew
// with its key: the switch makes the new OS CA and the re-signed node CAs the ones that issue, and
// node certificates issued before stay valid under the new root.
func TestRotateOSCAResignsEveryNodeCA(t *testing.T) {
	s := generate(t)
	if err := s.AddCluster("edge", "router", now); err != nil {
		t.Fatal(err)
	}
	oldRoot := s.OSCA.Certificate
	before, err := s.Clone()
	if err != nil {
		t.Fatal(err)
	}
	issued, err := pki.IssueNode(labNodeCA(t, s), pki.NodeNames{CommonName: "w1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.BeginRotation(RotateOSCA, "", now); err != nil {
		t.Fatal(err)
	}
	s = roundTrip(t, s)
	newRoot := s.Rotation.New.OSCA.Certificate
	if len(s.Rotation.New.NodeCAs) != 2 {
		t.Fatalf("the accept phase holds node CAs of %d clusters, want 2", len(s.Rotation.New.NodeCAs))
	}
	for c, resigned := range s.Rotation.New.NodeCAs {
		if resigned.Key != before.Clusters[c].NodeCA.Current.Key {
			t.Errorf("%s's re-signed node CA has another key", c)
		}
	}
	s.Rotation.Applied = true
	if err := s.SwitchRotation(); err != nil {
		t.Fatal(err)
	}
	if s.OSCA.Certificate != newRoot || !slices.Equal(s.Accepted.OSCA, []string{oldRoot}) {
		t.Error("the switch did not make the new OS CA the issuing one")
	}
	for _, c := range []string{"lab", "edge"} {
		ca := s.Clusters[c].NodeCA.Current.CertKey()
		if err := pki.ValidateNodeCA(ca, newRoot); err != nil {
			t.Errorf("%s's node CA after the switch: %v", c, err)
		}
		if ca.Key != before.Clusters[c].NodeCA.Current.Key {
			t.Errorf("%s's node CA changed its key", c)
		}
	}
	node, err := pki.IssueNode(labNodeCA(t, s), pki.NodeNames{CommonName: "w1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	// Nodes trust both roots until the finish.
	if _, err := pki.VerifyNode(node.Certificate, node.Key, s.OSCABundle(), now); err != nil {
		t.Error(err)
	}
	// A certificate the node CA issued before verifies through the re-signed node CA.
	chain := strings.SplitAfter(issued.Certificate, "-----END CERTIFICATE-----\n")[0] + labNodeCA(t, s).Certificate
	if _, err := pki.VerifyNode(chain, issued.Key, newRoot, now); err != nil {
		t.Errorf("an earlier node certificate under the new root: %v", err)
	}
	for _, step := range []func() error{
		func() error { return s.RecordApplied(now) }, s.RefreshRotation,
		func() error { return s.RecordApplied(now) }, s.FinishRotation,
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.Accepted.OSCA) != 0 {
		t.Error("the finish keeps the old OS CA")
	}
}

// TestEncryptionKeyNames checks that a new encryption key gets a name of its own, which the
// switch makes the encrypting key's.
func TestEncryptionKeyNames(t *testing.T) {
	s := generate(t)
	first := kube(t, s).EncryptionKeyName
	if first != "chalkos-20261006t120000z" {
		t.Errorf("a new secrets file's key is %s", first)
	}
	// Rotated at the time the first key was made, the new key needs a name of its own all the same.
	if err := s.BeginRotation(RotateEncryptionKey, "lab", now); err != nil {
		t.Fatal(err)
	}
	keys := kube(t, s).EncryptionKeys()
	if len(keys) != 2 || keys[0].Name != first || keys[1].Name == first || strings.Contains(keys[1].Name, ":") {
		t.Fatalf("keys while accepting: %v", keys)
	}
	s.Rotation.Applied = true
	if err := s.SwitchRotation(); err != nil {
		t.Fatal(err)
	}
	k := kube(t, s)
	if k.EncryptionKeyName != keys[1].Name || string(k.EncryptionKey) != string(keys[1].Key) {
		t.Errorf("the switch made %s the encrypting key, want %s", k.EncryptionKeyName, keys[1].Name)
	}
	if acc := k.Accepted.EncryptionKeys; len(acc) != 1 || acc[0].Name != first {
		t.Errorf("accepted after the switch: %v", acc)
	}
}

// TestOneRotationAtATime checks that a running rotation refuses another, naming it.
func TestOneRotationAtATime(t *testing.T) {
	s := generate(t)
	if err := s.BeginRotation(RotateServiceAccountKey, "lab", now); err != nil {
		t.Fatal(err)
	}
	for _, kind := range RotationKinds {
		var runs *ErrRotationRuns
		err := s.BeginRotation(kind, clusterOf(kind), now)
		if !errors.As(err, &runs) || !strings.Contains(err.Error(), "service-account-key") {
			t.Errorf("a rotation of the %s while one of the service-account key runs: %v", kind, err)
		}
	}
	if err := generatePtr(t).BeginRotation("everything", "", now); err == nil {
		t.Error("an unknown kind started")
	}
}

func generatePtr(t *testing.T) *Secrets {
	s := generate(t)
	return &s
}

// TestValidateRefusesInconsistentRotations checks what a secrets file that chalkctl did not
// write that way is refused for.
func TestValidateRefusesInconsistentRotations(t *testing.T) {
	other := generate(t)
	ok := kube(t, other)
	leaf, err := pki.IssueLeaf(ok.CA, pki.Leaf{CommonName: "leaf", Client: true}, now)
	if err != nil {
		t.Fatal(err)
	}
	otherSA, _ := pki.ServiceAccountPublicKey(ok.ServiceAccountKey)
	otherNodeCA := labNodeCA(t, other)
	allCAs := func(k *KubernetesSecrets) {
		k.Accepted.CA, k.Accepted.FrontProxyCA, k.Accepted.EtcdCA = []string{ok.CA.Certificate}, []string{ok.FrontProxyCA.Certificate}, []string{ok.EtcdCA.Certificate}
		k.Accepted.KubeletServingCA = []string{ok.KubeletServingCA.Certificate}
	}
	for name, edit := range map[string]func(s *Secrets, k *KubernetesSecrets){
		"accepted values without a rotation": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate}
		},
		"accepted Kubernetes values without a rotation": func(_ *Secrets, k *KubernetesSecrets) {
			k.Accepted.ServiceAccountKeys = []string{otherSA}
		},
		"an accepted leaf": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.CA = []string{leaf.Certificate}
			s.Rotation = &Rotation{Kind: RotateKubernetesCA, Cluster: "lab", Phase: PhaseRefresh, Switched: now}
		},
		"an accepted OS CA that is a node CA": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{otherNodeCA.Certificate}
			s.Rotation = &Rotation{Kind: RotateOSCA, Phase: PhaseRefresh, Switched: now}
		},
		"an accepted certificate followed by a key": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate + other.OSCA.Key}
			s.Rotation = &Rotation{Kind: RotateOSCA, Phase: PhaseRefresh, Switched: now}
		},
		"an accepted CA that is the issuing one": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.EtcdCA = []string{k.EtcdCA.Certificate}
			s.Rotation = &Rotation{Kind: RotateKubernetesCA, Cluster: "lab", Phase: PhaseRefresh, Switched: now}
		},
		"an unknown kind": func(s *Secrets, _ *KubernetesSecrets) {
			s.Rotation = &Rotation{Kind: "everything", Phase: PhaseAccept}
		},
		"an unknown phase": func(s *Secrets, _ *KubernetesSecrets) {
			s.Rotation = &Rotation{Kind: RotateOSCA, Phase: "done"}
		},
		"a Kubernetes rotation without its cluster": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.ServiceAccountKeys = []string{otherSA}
			s.Rotation = &Rotation{Kind: RotateServiceAccountKey, Phase: PhaseRefresh, Switched: now}
		},
		"a rotation of the OS CA with a cluster": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate}
			s.Rotation = &Rotation{Kind: RotateOSCA, Cluster: "lab", Phase: PhaseRefresh, Switched: now}
		},
		"values of another kind accepted": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.EncryptionKeys = []EncryptionKey{{Name: "old", Key: make([]byte, EncryptionKeySize)}}
			s.Rotation = &Rotation{Kind: RotateOSCA, Phase: PhaseFinish}
		},
		"two encryption keys of one name": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.EncryptionKeys = []EncryptionKey{{Name: k.EncryptionKeyName, Key: make([]byte, EncryptionKeySize)}}
			s.Rotation = &Rotation{Kind: RotateEncryptionKey, Cluster: "lab", Phase: PhaseRefresh, Switched: now}
		},
		"an encryption key name with a colon": func(_ *Secrets, k *KubernetesSecrets) {
			k.EncryptionKeyName = "a:b"
		},
		"a short accepted encryption key": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.EncryptionKeys = []EncryptionKey{{Name: "old", Key: []byte("short")}}
			s.Rotation = &Rotation{Kind: RotateEncryptionKey, Cluster: "lab", Phase: PhaseRefresh, Switched: now}
		},
		"a repeated service-account key": func(s *Secrets, k *KubernetesSecrets) {
			pub, _ := pki.ServiceAccountPublicKey(k.ServiceAccountKey)
			k.Accepted.ServiceAccountKeys = []string{pub}
			s.Rotation = &Rotation{Kind: RotateServiceAccountKey, Cluster: "lab", Phase: PhaseRefresh, Switched: now}
		},
		"a switch without its time": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.ServiceAccountKeys = []string{otherSA}
			s.Rotation = &Rotation{Kind: RotateServiceAccountKey, Cluster: "lab", Phase: PhaseSwitch, Applied: true}
		},
		"a refresh without the switch's time": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.ServiceAccountKeys = []string{otherSA}
			s.Rotation = &Rotation{Kind: RotateServiceAccountKey, Cluster: "lab", Phase: PhaseRefresh}
		},
		"new values after the switch": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate}
			s.Rotation = &Rotation{Kind: RotateOSCA, Phase: PhaseSwitch, Switched: now, New: &NewValues{OSCA: &other.OSCA, NodeCAs: map[string]*pki.CertKey{"lab": &otherNodeCA}}}
		},
		"an accept phase without new values": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate}
			s.Rotation = &Rotation{Kind: RotateOSCA, Phase: PhaseAccept}
		},
		"a new OS CA that is not accepted": func(s *Secrets, _ *KubernetesSecrets) {
			third := generate(t)
			s.Accepted.OSCA = []string{third.OSCA.Certificate}
			s.Rotation = &Rotation{Kind: RotateOSCA, Phase: PhaseAccept, New: &NewValues{OSCA: &other.OSCA, NodeCAs: map[string]*pki.CertKey{"lab": &otherNodeCA}}}
		},
		"new values of another kind": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate}
			s.Rotation = &Rotation{Kind: RotateOSCA, Phase: PhaseAccept, New: &NewValues{OSCA: &other.OSCA, NodeCAs: map[string]*pki.CertKey{"lab": &otherNodeCA}, ServiceAccountKey: ok.ServiceAccountKey}}
		},
		"a new OS CA in a rotation of the Kubernetes CAs": func(s *Secrets, k *KubernetesSecrets) {
			allCAs(k)
			s.Rotation = &Rotation{Kind: RotateKubernetesCA, Cluster: "lab", Phase: PhaseAccept, New: &NewValues{CA: &ok.CA, FrontProxyCA: &ok.FrontProxyCA, EtcdCA: &ok.EtcdCA, KubeletServingCA: &ok.KubeletServingCA, OSCA: &other.OSCA}}
		},
		"a node CA's rotation without the new node CA": func(s *Secrets, _ *KubernetesSecrets) {
			s.Rotation = &Rotation{Kind: RotateNodeCA, Cluster: "lab", Phase: PhaseAccept, New: &NewValues{}}
		},
		"a node CA's rotation with a new OS CA": func(s *Secrets, _ *KubernetesSecrets) {
			s.Rotation = &Rotation{Kind: RotateNodeCA, Cluster: "lab", Phase: PhaseAccept, New: &NewValues{OSCA: &other.OSCA, NodeCA: &otherNodeCA}}
		},
		"a node CA's rotation with a node CA of another OS CA": func(s *Secrets, _ *KubernetesSecrets) {
			s.Rotation = &Rotation{Kind: RotateNodeCA, Cluster: "lab", Phase: PhaseAccept, New: &NewValues{NodeCA: &otherNodeCA}}
		},
		"two accepted OS CAs": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate, generate(t).OSCA.Certificate}
			s.Rotation = &Rotation{Kind: RotateOSCA, Phase: PhaseRefresh, Switched: now}
		},
		"two accepted Kubernetes CAs": func(s *Secrets, k *KubernetesSecrets) {
			allCAs(k)
			k.Accepted.CA = append(k.Accepted.CA, kube(t, generate(t)).CA.Certificate)
			s.Rotation = &Rotation{Kind: RotateKubernetesCA, Cluster: "lab", Phase: PhaseRefresh, Switched: now}
		},
		"the Kubernetes CA accepted without the front-proxy and etcd CAs": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.CA = []string{ok.CA.Certificate}
			s.Rotation = &Rotation{Kind: RotateKubernetesCA, Cluster: "lab", Phase: PhaseRefresh, Switched: now}
		},
		"two accepted encryption keys": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.EncryptionKeys = []EncryptionKey{{Name: "a", Key: make([]byte, EncryptionKeySize)}, {Name: "b", Key: make([]byte, EncryptionKeySize)}}
			s.Rotation = &Rotation{Kind: RotateEncryptionKey, Cluster: "lab", Phase: PhaseRefresh, Switched: now}
		},
		"an accepted Kubernetes CA that is no root": func(s *Secrets, k *KubernetesSecrets) {
			allCAs(k)
			k.Accepted.CA = []string{otherNodeCA.Certificate}
			s.Rotation = &Rotation{Kind: RotateKubernetesCA, Cluster: "lab", Phase: PhaseRefresh, Switched: now}
		},
		"an encryption key name with a control character": func(_ *Secrets, k *KubernetesSecrets) {
			k.EncryptionKeyName = "a\x01b"
		},
		"an encryption key name with a delete character": func(_ *Secrets, k *KubernetesSecrets) {
			k.EncryptionKeyName = "a\x7fb"
		},
		"a finish that accepts old values": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate}
			s.Rotation = &Rotation{Kind: RotateOSCA, Phase: PhaseFinish, Switched: now}
		},
		"accepted values of another cluster": func(s *Secrets, _ *KubernetesSecrets) {
			addDeclared(t, s, "edge", "kubernetes", kubernetesDeclarations())
			edge, _ := s.KubernetesOf("edge")
			pub, _ := pki.ServiceAccountPublicKey(kube(t, generate(t)).ServiceAccountKey)
			edge.Accepted.ServiceAccountKeys = []string{pub}
			if err := s.SetKubernetes("edge", edge); err != nil {
				t.Fatal(err)
			}
			s.Rotation = &Rotation{Kind: RotateServiceAccountKey, Cluster: "lab", Phase: PhaseFinish}
		},
		"accepted values of a material outside Kubernetes": func(s *Secrets, _ *KubernetesSecrets) {
			if err := s.AddCluster("edge", "router", now); err != nil {
				t.Fatal(err)
			}
			s.Clusters["edge"].Materials = map[string]*Material{"token": {Type: "random", Current: Value{Value: []byte("new")}, Accepted: []Value{{Value: []byte("old")}}}}
		},
	} {
		s := generate(t)
		editKube(t, &s, func(k *KubernetesSecrets) { edit(&s, k) })
		err := s.Validate()
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "PRIVATE KEY") {
			t.Errorf("%s: the error holds a key", name)
		}
	}
}

// TestSecretsRedacted checks that printing the secrets, with or without a rotation, shows no key or
// secret, not even what a rotation adds.
func TestSecretsRedacted(t *testing.T) {
	for _, kind := range []RotationKind{"", RotateServiceAccountKey, RotateEncryptionKey, RotateOSCA, RotateNodeCA} {
		s := generate(t)
		values := []any{kube(t, s).Accepted}
		if kind != "" {
			if err := s.BeginRotation(kind, clusterOf(kind), now); err != nil {
				t.Fatal(err)
			}
			values = []any{kube(t, s).Accepted, s.Rotation, *s.Rotation}
		}
		k := kube(t, s)
		ck := k.CA
		values = append(values, s, k, ck, &ck, *s.Clusters["lab"], *s.Clusters["lab"].Materials["encryptionKey"])
		secrets := []string{string(s.RecoverySecret), hex.EncodeToString(s.RecoverySecret), base64.StdEncoding.EncodeToString(s.RecoverySecret)}
		if n := s.Rotation; n != nil && n.New != nil {
			secrets = append(secrets, n.New.ServiceAccountKey)
			if n.New.OSCA != nil {
				secrets = append(secrets, n.New.OSCA.Key)
			}
			if n.New.NodeCA != nil {
				secrets = append(secrets, n.New.NodeCA.Key)
			}
		}
		for _, key := range k.EncryptionKeys() {
			secrets = append(secrets, base64.StdEncoding.EncodeToString(key.Key), hex.EncodeToString(key.Key), fmt.Sprint(key.Key), string(key.Key))
		}
		for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
			for _, value := range values {
				out := fmt.Sprintf(format, value)
				for _, secret := range secrets {
					if secret != "" && strings.Contains(out, strings.TrimSpace(secret)) {
						t.Errorf("%q: %s of %T holds a secret: %s", kind, format, value, out)
					}
				}
				if strings.Contains(out, "PRIVATE KEY") {
					t.Errorf("%q: %s of %T holds a key: %s", kind, format, value, out)
				}
			}
		}
		if out := fmt.Sprint(k); !strings.Contains(out, "CN=kubernetes") {
			t.Errorf("formatted Kubernetes secrets do not name the CA: %s", out)
		}
	}
}

func TestEncryptionKeyFingerprint(t *testing.T) {
	key := EncryptionKey{Name: "a", Key: []byte("0123456789abcdef0123456789abcdef")}
	other := EncryptionKey{Name: "a", Key: []byte("0123456789abcdef0123456789abcdeF")}
	if key.Fingerprint() == other.Fingerprint() || len(key.Fingerprint()) != 64 {
		t.Errorf("fingerprints %s and %s", key.Fingerprint(), other.Fingerprint())
	}
	if strings.Contains(key.Fingerprint(), fmt.Sprintf("%x", key.Key)) {
		t.Error("the fingerprint holds the key")
	}
}

// TestClientsIssueFromTheNewCAOnceAccepted checks that client files and kubeconfigs come from
// the new CA once every node accepts it, so the finish keeps them working, and from the issuing
// one otherwise.
func TestClientsIssueFromTheNewCAOnceAccepted(t *testing.T) {
	s := generate(t)
	kubeconfigCA := func(s Secrets) pki.CertKey {
		t.Helper()
		ca, err := s.KubeconfigCA("lab")
		if err != nil {
			t.Fatal(err)
		}
		return ca
	}
	if s.ClientCA() != s.OSCA || kubeconfigCA(s) != kube(t, s).CA {
		t.Error("without a rotation, clients are not issued from the issuing CAs")
	}
	if err := s.BeginRotation(RotateOSCA, "", now); err != nil {
		t.Fatal(err)
	}
	if s.ClientCA() != s.OSCA {
		t.Error("client files come from the new OS CA before every node accepts it")
	}
	if err := s.RecordApplied(now); err != nil {
		t.Fatal(err)
	}
	if s.ClientCA() != *s.Rotation.New.OSCA {
		t.Error("client files do not come from the new OS CA once every node accepts it")
	}
	if kubeconfigCA(s) != kube(t, s).CA {
		t.Error("a rotation of the OS CA changes what kubeconfigs come from")
	}

	k := generate(t)
	addDeclared(t, &k, "edge", "kubernetes", kubernetesDeclarations())
	if err := k.BeginRotation(RotateKubernetesCA, "lab", now); err != nil {
		t.Fatal(err)
	}
	if kubeconfigCA(k) != kube(t, k).CA {
		t.Error("kubeconfigs come from the new CA before every node accepts it")
	}
	if err := k.RecordApplied(now); err != nil {
		t.Fatal(err)
	}
	if edge, err := k.KubeconfigCA("edge"); err != nil || edge != k.Clusters["edge"].Materials["ca"].Current.CertKey() {
		t.Errorf("kubeconfigs of another cluster come from the rotated cluster's CA: %v", err)
	}
	if kubeconfigCA(k) != *k.Rotation.New.CA || k.ClientCA() != k.OSCA {
		t.Error("once every node accepts the new Kubernetes CA, kubeconfigs do not come from it alone")
	}
}
