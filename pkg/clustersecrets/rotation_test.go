package clustersecrets

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/trevex/chalkos/pkg/materials"
	"maps"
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
func trusted(t *testing.T, s Secrets, kind string) []string {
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
	case TargetOSCA:
		certs(s.OSCABundle())
	case TargetNodeCA:
		bundle, err := s.NodeCABundle("lab")
		if err != nil {
			t.Fatal(err)
		}
		certs(bundle)
	case "cas":
		certs(k.CABundle(), k.FrontProxyCABundle(), k.EtcdCABundle(), k.KubeletServingCABundle())
	case "serviceAccountKey":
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
	case "encryptionKey":
		for _, key := range k.EncryptionKeys() {
			out = append(out, key.Name)
		}
	}
	return out
}

// targets are the targets the phase tests rotate, with the cluster a phase method takes.
var targets = []struct{ name, cluster string }{
	{TargetOSCA, ""}, {TargetNodeCA, "lab"}, {"cas", "lab"}, {"serviceAccountKey", "lab"}, {"encryptionKey", "lab"},
}

// begin begins rotating the target in s, with the Kubernetes declarations for lab.
func begin(s *Secrets, name, cluster string, at time.Time) error {
	return s.BeginRotation(Target{Cluster: cluster, Name: name}, kubernetesDeclarations(), at)
}

// TestRotationPhases runs each target's phases on the secrets file: accept adds the new value
// after the issuing one, switch makes it the issuing one and accepts the old one, finish drops
// the old one, and nothing else in the file changes.
func TestRotationPhases(t *testing.T) {
	for _, tc := range targets {
		kind, cluster := tc.name, tc.cluster
		t.Run(kind, func(t *testing.T) {
			s := generate(t)
			before := trusted(t, s, kind)
			if len(before) == 0 || (kind != "cas" && len(before) != 1) {
				t.Fatalf("trusted before: %v", before)
			}
			others := map[string][]string{}
			for _, o := range targets {
				if o.name != kind {
					others[o.name] = trusted(t, s, o.name)
				}
			}
			if err := begin(&s, kind, cluster, now); err != nil {
				t.Fatal(err)
			}
			s = roundTrip(t, s)
			if r := s.RotationOf(cluster); r == nil || r.Target != kind {
				t.Fatalf("the record of %q is %v", cluster, r)
			}
			if cluster != "" && s.Rotation != nil {
				t.Errorf("a cluster's rotation is recorded at the top level: %v", s.Rotation)
			}
			accepting := trusted(t, s, kind)
			old := len(before)
			if len(accepting) != 2*old || !slices.Equal(accepting[:old], firstOfEach(before, kind)) && kind != "cas" {
				t.Fatalf("trusted while accepting: %v, want %v followed by the new values", accepting, before)
			}
			r := s.RotationOf(cluster)
			if r.Phase != PhaseAccept || r.Applied {
				t.Fatalf("rotation %v, want the accept phase, not applied", r)
			}
			// The issuing values change only at the switch.
			if !slices.Equal(firstOfEach(accepting, kind), firstOfEach(before, kind)) {
				t.Errorf("the accept phase changed the issuing value")
			}
			if err := s.SwitchRotation(cluster); err == nil {
				t.Fatal("switched before every node applied the accept phase")
			}
			if err := s.RecordApplied(cluster, now); err != nil {
				t.Fatal(err)
			}
			if err := s.SwitchRotation(cluster); err != nil {
				t.Fatal(err)
			}
			s = roundTrip(t, s)
			switched := trusted(t, s, kind)
			if !sameSet(switched, accepting) || slices.Equal(firstOfEach(switched, kind), firstOfEach(before, kind)) {
				t.Errorf("trusted after the switch: %v, want the same values as %v with the new one issuing", switched, accepting)
			}
			if r := s.RotationOf(cluster); !r.Switched.IsZero() || r.OSCA != nil {
				t.Errorf("rotation after the switch: switched %v, new OS CA %v", r.Switched, r.OSCA)
			}
			if err := s.FinishRotation(cluster); err == nil {
				t.Fatal("finished before the refresh")
			}
			// The switch counts from when every node applied it.
			later := now.Add(time.Minute)
			if err := s.RecordApplied(cluster, later); err != nil {
				t.Fatal(err)
			}
			if !s.RotationOf(cluster).Switched.Equal(later) {
				t.Errorf("the switch applied at %v is recorded at %v", later, s.RotationOf(cluster).Switched)
			}
			if err := s.RefreshRotation(cluster); err != nil {
				t.Fatal(err)
			}
			if err := s.FinishRotation(cluster); err == nil {
				t.Fatal("finished before every node applied the refresh")
			}
			if err := s.RecordApplied(cluster, later.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if !s.RotationOf(cluster).Switched.Equal(later) {
				t.Errorf("the refresh applied moved the switch to %v", s.RotationOf(cluster).Switched)
			}
			// A node that is sent the switch only in the refresh moves it: the finish waits until
			// the refresh is recorded applied again.
			if err := s.MarkLateSwitch(cluster); err != nil {
				t.Fatal(err)
			}
			s = roundTrip(t, s)
			if err := s.FinishRotation(cluster); err == nil {
				t.Fatal("finished while a late switch was not recorded")
			}
			if err := s.RecordApplied(cluster, later.Add(2*time.Hour)); err != nil || !s.RotationOf(cluster).Switched.Equal(later.Add(2*time.Hour)) || s.RotationOf(cluster).LateSwitch {
				t.Errorf("the refresh applied after a late switch: %v; %v", err, s.RotationOf(cluster))
			}
			if err := s.FinishRotation(cluster); err != nil {
				t.Fatal(err)
			}
			if err := s.MarkLateSwitch(cluster); err == nil {
				t.Error("marked a late switch at the finish")
			}
			s = roundTrip(t, s)
			finished := trusted(t, s, kind)
			// A node CA's finish still accepts the old one, so a node that missed the refresh is
			// reached; the end drops it.
			if kind == TargetNodeCA {
				finished = finished[:1]
			}
			if !slices.Equal(finished, firstOfEach(switched, kind)) {
				t.Errorf("trusted after the finish: %v, want only the new values %v", finished, firstOfEach(switched, kind))
			}
			if err := s.EndRotation(cluster); err == nil {
				t.Fatal("ended before every node applied the finish")
			}
			if err := s.RecordApplied(cluster, later); err != nil {
				t.Fatal(err)
			}
			if err := s.EndRotation(cluster); err != nil {
				t.Fatal(err)
			}
			s = roundTrip(t, s)
			if r := s.RotationOf(cluster); r != nil || !slices.Equal(trusted(t, s, kind), finished) {
				t.Errorf("after the rotation: %v, trusted %v", r, trusted(t, s, kind))
			}
			for k, want := range others {
				// The OS CA's rotation signs the node CA anew, with its key.
				if kind == TargetOSCA && k == TargetNodeCA {
					continue
				}
				if got := trusted(t, s, k); !slices.Equal(got, want) {
					t.Errorf("rotating %s changed %s: %v, want %v", kind, k, got, want)
				}
			}
		})
	}
}

// TestBeginRotationOfAGroup records the rotation of a group in its cluster, with the next value of
// each of its materials, and changes nothing else.
func TestBeginRotationOfAGroup(t *testing.T) {
	s := generate(t)
	addDeclared(t, &s, "db-a", "kubernetes", kubernetesDeclarations())
	dbA, _ := json.Marshal(s.Clusters["db-a"])
	if err := begin(&s, "cas", "lab", now); err != nil {
		t.Fatal(err)
	}
	r := s.Clusters["lab"].Rotation
	want := Rotation{Target: "cas", Materials: []string{"ca", "etcdCA", "frontProxyCA", "kubeletServingCA"}, Phase: PhaseAccept, Begun: now}
	if r == nil || r.Target != want.Target || !slices.Equal(r.Materials, want.Materials) || r.Phase != want.Phase || !r.Begun.Equal(now) {
		t.Fatalf("the record is %v %v, want %v %v", r, r.Materials, want, want.Materials)
	}
	for name, m := range s.Clusters["lab"].Materials {
		if slices.Contains(want.Materials, name) != (m.Next != nil) {
			t.Errorf("material %s: next %v", name, m.Next)
		}
		if m.Next != nil && (m.Next.Key == "" || pki.ValidateCA(m.Next.CertKey()) != nil) {
			t.Errorf("material %s: the next value is no CA with its key", name)
		}
	}
	if s.Rotation != nil {
		t.Errorf("the top-level record is %v", s.Rotation)
	}
	if after, _ := json.Marshal(s.Clusters["db-a"]); string(after) != string(dbA) {
		t.Error("rotating lab changed db-a")
	}
}

// TestBeginRotationAdoptsTheDeclaration generates the next value from the declaration as it is
// now, and moves the material's declaration digest to it.
func TestBeginRotationAdoptsTheDeclaration(t *testing.T) {
	s := generate(t)
	d := kubernetesDeclarations()
	ca := d.Materials["ca"]
	ca.Subject = &materials.Subject{CommonName: "kubernetes-lab"}
	ca.Lifetime = "5y"
	d.Materials["ca"] = ca
	if adopt := s.Adopt("lab", d); len(adopt) != 1 || adopt[0].Material != "ca" {
		t.Fatalf("Adopt = %v, want ca", adopt)
	}
	if err := s.BeginRotation(Target{Cluster: "lab", Name: "cas"}, d, now); err != nil {
		t.Fatal(err)
	}
	cert, _, err := s.Clusters["lab"].Materials["ca"].Next.CertKey().Parse()
	if err != nil {
		t.Fatal(err)
	}
	if cert.Subject.CommonName != "kubernetes-lab" || cert.NotAfter.Sub(pki.IssuedAt(cert)) != 5*365*24*time.Hour {
		t.Errorf("the next CA is %s for %v", cert.Subject, cert.NotAfter.Sub(pki.IssuedAt(cert)))
	}
	if err := s.RecordApplied("lab", now); err != nil {
		t.Fatal(err)
	}
	if err := s.SwitchRotation("lab"); err != nil {
		t.Fatal(err)
	}
	if got := s.Clusters["lab"].Materials["ca"].Declaration; got != ca.Digest() {
		t.Errorf("the declaration is %s, want %s", got, ca.Digest())
	}
	if adopt := s.Adopt("lab", d); len(adopt) != 0 {
		t.Errorf("after the switch Adopt = %v", adopt)
	}
}

func TestBeginRotationRefusesAChangedType(t *testing.T) {
	s := generate(t)
	d := &materials.Declarations{Materials: map[string]materials.Material{"k": {Type: materials.Random, Bytes: 16}}}
	addDeclared(t, &s, "db", "", d)
	d.Materials["k"] = materials.Material{Type: materials.SigningKey, Algorithm: "ed25519"}
	err := s.BeginRotation(Target{Cluster: "db", Name: "k"}, d, now)
	if want := "material db/k is a random in the secrets file and a signing-key in the image's declarations; declare it under a new name"; err == nil || err.Error() != want {
		t.Errorf("BeginRotation = %v, want %q", err, want)
	}
}

// TestBeginRotationGeneratesEachType generates a next value of each type from its declaration.
func TestBeginRotationGeneratesEachType(t *testing.T) {
	s := generate(t)
	d := &materials.Declarations{Materials: map[string]materials.Material{
		"sign":  {Type: materials.SigningKey, Algorithm: "ed25519"},
		"named": {Type: materials.NamedSymmetricKey, Bytes: 16, NameTemplate: "k-{time}"},
		"value": {Type: materials.Random, Bytes: 24},
	}}
	addDeclared(t, &s, "db", "", d)
	later := now.Add(time.Hour)
	for _, name := range []string{"sign", "named", "value"} {
		if err := s.BeginRotation(Target{Cluster: "db", Name: name}, d, later); err != nil {
			t.Fatal(err)
		}
		next := *s.Clusters["db"].Materials[name].Next
		switch name {
		case "sign":
			key, err := parsePrivateKey(next.Key)
			if _, ok := key.(ed25519.PrivateKey); err != nil || !ok {
				t.Errorf("the next signing key is %T, %v", key, err)
			}
		case "named":
			if next.Name != KeyName("k-{time}", later) {
				t.Errorf("the next key is named %s", next.Name)
			}
		case "value":
			if len(next.Value) != 24 {
				t.Errorf("the next value has %d bytes", len(next.Value))
			}
		}
		for _, step := range []func() error{
			func() error { return s.RecordApplied("db", later) }, func() error { return s.SwitchRotation("db") },
			func() error { return s.RecordApplied("db", later) }, func() error { return s.RefreshRotation("db") },
			func() error { return s.RecordApplied("db", later) }, func() error { return s.FinishRotation("db") },
			func() error { return s.RecordApplied("db", later) }, func() error { return s.EndRotation("db") },
		} {
			if err := step(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// TestRotationsOfTwoClustersAtOnce records a rotation in each of two clusters, which advance each
// on its own.
func TestRotationsOfTwoClustersAtOnce(t *testing.T) {
	s := generate(t)
	addDeclared(t, &s, "db-a", "kubernetes", kubernetesDeclarations())
	if err := begin(&s, "cas", "lab", now); err != nil {
		t.Fatal(err)
	}
	if err := begin(&s, "serviceAccountKey", "db-a", now); err != nil {
		t.Fatal(err)
	}
	s = roundTrip(t, s)
	if err := s.RecordApplied("lab", now); err != nil {
		t.Fatal(err)
	}
	if err := s.SwitchRotation("lab"); err != nil {
		t.Fatal(err)
	}
	if r := s.Clusters["db-a"].Rotation; r == nil || r.Phase != PhaseAccept || r.Applied {
		t.Errorf("switching lab changed db-a's record: %v", r)
	}
	if err := s.Validate(); err != nil {
		t.Error(err)
	}
}

// TestOneRotationPerCluster refuses a second rotation of a cluster, naming the one that runs.
func TestOneRotationPerCluster(t *testing.T) {
	s := generate(t)
	if err := begin(&s, "cas", "lab", now); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"serviceAccountKey", TargetNodeCA} {
		err := begin(&s, name, "lab", now)
		var runs *ErrRotationRuns
		if !errors.As(err, &runs) || runs.Target != (Target{"lab", "cas"}) || err.Error() != "rotation lab/cas is in its accept phase; finish it first" {
			t.Errorf("a rotation of %s while lab/cas runs: %v", name, err)
		}
	}
	if err := begin(&s, TargetOSCA, "", now); err != nil {
		t.Fatal(err)
	}
	if err := begin(&s, TargetOSCA, "", now); err == nil || err.Error() != "rotation os-ca is in its accept phase; finish it first" {
		t.Errorf("a second rotation of the OS CA: %v", err)
	}
}

// TestOSCAAndNodeCAExcludeEachOther refuses a rotation of the OS CA while a node CA rotates and
// the converse: both change node CAs.
func TestOSCAAndNodeCAExcludeEachOther(t *testing.T) {
	s := generate(t)
	if err := begin(&s, TargetNodeCA, "lab", now); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordApplied("lab", now); err != nil {
		t.Fatal(err)
	}
	if err := s.SwitchRotation("lab"); err != nil {
		t.Fatal(err)
	}
	err := begin(&s, TargetOSCA, "", now)
	if want := "the node CA of lab rotates (rotate lab/node-ca, phase switch); the OS CA rotation re-signs node CAs, so finish that first"; err == nil || err.Error() != want {
		t.Errorf("os-ca while lab/node-ca runs: %v", err)
	}
	s = generate(t)
	if err := begin(&s, TargetOSCA, "", now); err != nil {
		t.Fatal(err)
	}
	err = begin(&s, TargetNodeCA, "lab", now)
	if want := "the OS CA rotates (rotate os-ca, phase accept); the OS CA rotation re-signs node CAs, so finish that first"; err == nil || err.Error() != want {
		t.Errorf("lab/node-ca while os-ca runs: %v", err)
	}
}

// TestOSCARotationBesideAClusterRotation runs an OS CA rotation beside one of a cluster's
// materials.
func TestOSCARotationBesideAClusterRotation(t *testing.T) {
	s := generate(t)
	if err := begin(&s, "cas", "lab", now); err != nil {
		t.Fatal(err)
	}
	if err := begin(&s, TargetOSCA, "", now); err != nil {
		t.Fatal(err)
	}
	s = roundTrip(t, s)
	if s.Rotation == nil || s.Clusters["lab"].Rotation == nil {
		t.Fatalf("records: %v, %v", s.Rotation, s.Clusters["lab"].Rotation)
	}
	for _, cluster := range []string{"", "lab"} {
		if err := s.RecordApplied(cluster, now); err != nil {
			t.Fatal(err)
		}
		if err := s.SwitchRotation(cluster); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Validate(); err != nil {
		t.Error(err)
	}
}

func TestBeginRotationRefusals(t *testing.T) {
	s := generate(t)
	if err := s.AddCluster("edge", "router", now); err != nil {
		t.Fatal(err)
	}
	if err := begin(&s, "cas", "nope", now); err == nil || !strings.Contains(err.Error(), "holds no cluster nope") {
		t.Errorf("BeginRotation of a cluster the file lacks = %v", err)
	}
	if err := s.BeginRotation(Target{Cluster: "edge", Name: "cas"}, nil, now); err == nil || !strings.Contains(err.Error(), "declare no materials") {
		t.Errorf("BeginRotation of a group without declarations = %v", err)
	}
	if s.Rotation != nil || s.Clusters["edge"].Rotation != nil || s.Clusters["lab"].Rotation != nil {
		t.Error("a refused rotation is recorded")
	}
}

// TestRotateNodeCAOfOneCluster runs the node CA's phases on lab: the new node CA is held next and
// accepted besides the old one until the switch makes it the one that issues, and edge's stays.
func TestRotateNodeCAOfOneCluster(t *testing.T) {
	s := generate(t)
	if err := s.AddCluster("edge", "router", now); err != nil {
		t.Fatal(err)
	}
	before, err := s.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if err := begin(&s, TargetNodeCA, "lab", now); err != nil {
		t.Fatal(err)
	}
	s = roundTrip(t, s)
	n := s.Clusters["lab"].NodeCA.Next
	if n == nil || labNodeCA(t, s) != labNodeCA(t, before) || len(s.Accepted.OSCA) != 0 || len(s.Clusters["lab"].NodeCA.Accepted) != 0 {
		t.Fatalf("after the start: next %v, node CA changed %v", n, labNodeCA(t, s) != labNodeCA(t, before))
	}
	if err := pki.ValidateNodeCA(n.CertKey(), s.OSCA.Certificate); err != nil {
		t.Errorf("the new node CA: %v", err)
	}
	next := n.CertKey()
	for _, step := range []func() error{func() error { return s.RecordApplied("lab", now) }, func() error { return s.SwitchRotation("lab") }} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	s = roundTrip(t, s)
	if labNodeCA(t, s) != next || s.Clusters["lab"].NodeCA.Next != nil {
		t.Fatal("after the switch the new node CA does not issue")
	}
	if acc := s.Clusters["lab"].NodeCA.Accepted; len(acc) != 1 || acc[0].Certificate != labNodeCA(t, before).Certificate {
		t.Errorf("after the switch lab accepts %v, want the old node CA", acc)
	}
	for _, step := range []func() error{
		func() error { return s.RecordApplied("lab", now) }, func() error { return s.RefreshRotation("lab") },
		func() error { return s.RecordApplied("lab", now) }, func() error { return s.FinishRotation("lab") },
		func() error { return s.RecordApplied("lab", now) }, func() error { return s.EndRotation("lab") },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	s = roundTrip(t, s)
	if s.Clusters["lab"].Rotation != nil || s.OSCA != before.OSCA || kube(t, s).CA != kube(t, before).CA || labNodeCA(t, s) != next || len(s.Clusters["lab"].NodeCA.Accepted) != 0 {
		t.Errorf("after the rotation: %v", s.Clusters["lab"].Rotation)
	}
	if s.Clusters["edge"].NodeCA.Current.CertKey() != before.Clusters["edge"].NodeCA.Current.CertKey() {
		t.Error("rotating lab's node CA changed edge's")
	}
}

// firstOfEach returns the issuing values: for the Kubernetes CAs the first of each of the four
// bundles, which hold the same number of values; for the others the first.
func firstOfEach(values []string, kind string) []string {
	if kind != "cas" {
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
	if err := begin(&s, TargetOSCA, "", now); err != nil {
		t.Fatal(err)
	}
	s = roundTrip(t, s)
	newRoot := s.Rotation.OSCA.Certificate
	for _, c := range []string{"lab", "edge"} {
		next := s.Clusters[c].NodeCA.Next
		if next == nil || next.Key != before.Clusters[c].NodeCA.Current.Key {
			t.Errorf("%s's re-signed node CA is missing or has another key", c)
		}
		// Nodes trust the re-signed node CA through the new OS CA, not as a node CA accepted.
		if bundle, _ := s.NodeCABundle(c); bundle != before.Clusters[c].NodeCA.Current.Certificate {
			t.Errorf("%s's node CA bundle changed in the OS CA's accept phase", c)
		}
	}
	if err := s.RecordApplied("", now); err != nil {
		t.Fatal(err)
	}
	if err := s.SwitchRotation(""); err != nil {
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
		func() error { return s.RecordApplied("", now) }, func() error { return s.RefreshRotation("") },
		func() error { return s.RecordApplied("", now) }, func() error { return s.FinishRotation("") },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.Accepted.OSCA) != 0 {
		t.Error("the finish keeps the old OS CA")
	}
}

// TestAddClusterDuringTheOSCARotation signs a cluster added in the OS CA's accept phase anew too.
func TestAddClusterDuringTheOSCARotation(t *testing.T) {
	s := generate(t)
	if err := begin(&s, TargetOSCA, "", now); err != nil {
		t.Fatal(err)
	}
	if err := s.AddCluster("edge", "router", now); err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if next := s.Clusters["edge"].NodeCA.Next; next == nil || pki.ValidateNodeCA(next.CertKey(), s.Rotation.OSCA.Certificate) != nil {
		t.Error("the added cluster's node CA is not re-signed by the new OS CA")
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
	if err := begin(&s, "encryptionKey", "lab", now); err != nil {
		t.Fatal(err)
	}
	keys := kube(t, s).EncryptionKeys()
	if len(keys) != 2 || keys[0].Name != first || keys[1].Name == first || strings.Contains(keys[1].Name, ":") {
		t.Fatalf("keys while accepting: %v", keys)
	}
	if err := s.RecordApplied("lab", now); err != nil {
		t.Fatal(err)
	}
	if err := s.SwitchRotation("lab"); err != nil {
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
	record := func(s *Secrets, r Rotation) { s.Clusters["lab"].Rotation = &r }
	casRefresh := Rotation{Target: "cas", Materials: []string{"ca", "etcdCA", "frontProxyCA", "kubeletServingCA"}, Phase: PhaseRefresh, Switched: now}
	saRefresh := Rotation{Target: "serviceAccountKey", Materials: []string{"serviceAccountKey"}, Phase: PhaseRefresh, Switched: now}
	encRefresh := Rotation{Target: "encryptionKey", Materials: []string{"encryptionKey"}, Phase: PhaseRefresh, Switched: now}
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
			allCAs(k)
			k.Accepted.CA = []string{leaf.Certificate}
			record(s, casRefresh)
		},
		"an accepted OS CA that is a node CA": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{otherNodeCA.Certificate}
			s.Rotation = &Rotation{Target: TargetOSCA, Phase: PhaseRefresh, Switched: now}
		},
		"an accepted certificate followed by a key": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate + other.OSCA.Key}
			s.Rotation = &Rotation{Target: TargetOSCA, Phase: PhaseRefresh, Switched: now}
		},
		"an accepted CA that is the issuing one": func(s *Secrets, k *KubernetesSecrets) {
			allCAs(k)
			k.Accepted.EtcdCA = []string{k.EtcdCA.Certificate}
			record(s, casRefresh)
		},
		"a top-level rotation of a material": func(s *Secrets, _ *KubernetesSecrets) {
			s.Rotation = &Rotation{Target: "cas", Phase: PhaseAccept}
		},
		"a cluster's rotation of the OS CA": func(s *Secrets, _ *KubernetesSecrets) {
			record(s, Rotation{Target: TargetOSCA, Phase: PhaseFinish})
		},
		"an unknown phase": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.ServiceAccountKeys = []string{otherSA}
			record(s, Rotation{Target: "serviceAccountKey", Materials: []string{"serviceAccountKey"}, Phase: "done"})
		},
		"a rotation of a material the cluster lacks": func(s *Secrets, _ *KubernetesSecrets) {
			record(s, Rotation{Target: "token", Materials: []string{"token"}, Phase: PhaseFinish})
		},
		"a rotation that names a material twice": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.ServiceAccountKeys = []string{otherSA}
			record(s, Rotation{Target: "serviceAccountKey", Materials: []string{"serviceAccountKey", "serviceAccountKey"}, Phase: PhaseRefresh, Switched: now})
		},
		"a rotation of no material": func(s *Secrets, _ *KubernetesSecrets) {
			record(s, Rotation{Target: "cas", Phase: PhaseFinish})
		},
		"values of another material accepted": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.EncryptionKeys = []EncryptionKey{{Name: "old", Key: make([]byte, EncryptionKeySize)}}
			record(s, Rotation{Target: "serviceAccountKey", Materials: []string{"serviceAccountKey"}, Phase: PhaseFinish})
		},
		"two encryption keys of one name": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.EncryptionKeys = []EncryptionKey{{Name: k.EncryptionKeyName, Key: make([]byte, EncryptionKeySize)}}
			record(s, encRefresh)
		},
		"an encryption key name with a colon": func(_ *Secrets, k *KubernetesSecrets) {
			k.EncryptionKeyName = "a:b"
		},
		"a short accepted encryption key": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.EncryptionKeys = []EncryptionKey{{Name: "old", Key: []byte("short")}}
			record(s, encRefresh)
		},
		"a repeated service-account key": func(s *Secrets, k *KubernetesSecrets) {
			pub, _ := pki.ServiceAccountPublicKey(k.ServiceAccountKey)
			k.Accepted.ServiceAccountKeys = []string{pub}
			record(s, saRefresh)
		},
		"a switch without its time": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.ServiceAccountKeys = []string{otherSA}
			record(s, Rotation{Target: "serviceAccountKey", Materials: []string{"serviceAccountKey"}, Phase: PhaseSwitch, Applied: true})
		},
		"a refresh without the switch's time": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.ServiceAccountKeys = []string{otherSA}
			record(s, Rotation{Target: "serviceAccountKey", Materials: []string{"serviceAccountKey"}, Phase: PhaseRefresh})
		},
		"a new OS CA after the switch": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate}
			s.Rotation = &Rotation{Target: TargetOSCA, Phase: PhaseSwitch, Switched: now, OSCA: &other.OSCA}
		},
		"an accept phase without the new OS CA": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate}
			s.Rotation = &Rotation{Target: TargetOSCA, Phase: PhaseAccept}
		},
		"a new OS CA that is not accepted": func(s *Secrets, _ *KubernetesSecrets) {
			third := generate(t)
			s.Accepted.OSCA = []string{third.OSCA.Certificate}
			s.Rotation = &Rotation{Target: TargetOSCA, Phase: PhaseAccept, OSCA: &other.OSCA}
		},
		"a next value outside a rotation": func(s *Secrets, _ *KubernetesSecrets) {
			v := Value{Certificate: ok.CA.Certificate, Key: ok.CA.Key}
			s.Clusters["lab"].Materials["etcdCA"].Next = &v
		},
		"an accept phase without the next value": func(s *Secrets, _ *KubernetesSecrets) {
			record(s, Rotation{Target: "serviceAccountKey", Materials: []string{"serviceAccountKey"}, Phase: PhaseAccept})
		},
		"a node CA's rotation without the new node CA": func(s *Secrets, _ *KubernetesSecrets) {
			record(s, Rotation{Target: TargetNodeCA, Phase: PhaseAccept})
		},
		"a node CA's rotation with a node CA of another OS CA": func(s *Secrets, _ *KubernetesSecrets) {
			v := Value{Certificate: otherNodeCA.Certificate, Key: otherNodeCA.Key}
			s.Clusters["lab"].NodeCA.Next = &v
			record(s, Rotation{Target: TargetNodeCA, Phase: PhaseAccept})
		},
		"a node CA's rotation beside the OS CA's": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate}
			s.Rotation = &Rotation{Target: TargetOSCA, Phase: PhaseRefresh, Switched: now}
			s.Clusters["lab"].NodeCA.Accepted = []Value{{Certificate: otherNodeCA.Certificate}}
			record(s, Rotation{Target: TargetNodeCA, Phase: PhaseRefresh, Switched: now})
		},
		"two accepted OS CAs": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate, generate(t).OSCA.Certificate}
			s.Rotation = &Rotation{Target: TargetOSCA, Phase: PhaseRefresh, Switched: now}
		},
		"two accepted Kubernetes CAs": func(s *Secrets, k *KubernetesSecrets) {
			allCAs(k)
			k.Accepted.CA = append(k.Accepted.CA, kube(t, generate(t)).CA.Certificate)
			record(s, casRefresh)
		},
		"the Kubernetes CA accepted without the front-proxy and etcd CAs": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.CA = []string{ok.CA.Certificate}
			record(s, casRefresh)
		},
		"two accepted encryption keys": func(s *Secrets, k *KubernetesSecrets) {
			k.Accepted.EncryptionKeys = []EncryptionKey{{Name: "a", Key: make([]byte, EncryptionKeySize)}, {Name: "b", Key: make([]byte, EncryptionKeySize)}}
			record(s, encRefresh)
		},
		"an accepted Kubernetes CA that is no root": func(s *Secrets, k *KubernetesSecrets) {
			allCAs(k)
			k.Accepted.CA = []string{otherNodeCA.Certificate}
			record(s, casRefresh)
		},
		"an encryption key name with a control character": func(_ *Secrets, k *KubernetesSecrets) {
			k.EncryptionKeyName = "a\x01b"
		},
		"an encryption key name with a delete character": func(_ *Secrets, k *KubernetesSecrets) {
			k.EncryptionKeyName = "a\x7fb"
		},
		"a finish that accepts old values": func(s *Secrets, _ *KubernetesSecrets) {
			s.Accepted.OSCA = []string{other.OSCA.Certificate}
			s.Rotation = &Rotation{Target: TargetOSCA, Phase: PhaseFinish, Switched: now}
		},
		"accepted values of another cluster": func(s *Secrets, _ *KubernetesSecrets) {
			addDeclared(t, s, "edge", "kubernetes", kubernetesDeclarations())
			edge, _ := s.KubernetesOf("edge")
			pub, _ := pki.ServiceAccountPublicKey(kube(t, generate(t)).ServiceAccountKey)
			edge.Accepted.ServiceAccountKeys = []string{pub}
			if err := s.setKubernetes("edge", edge); err != nil {
				t.Fatal(err)
			}
			record(s, Rotation{Target: "serviceAccountKey", Materials: []string{"serviceAccountKey"}, Phase: PhaseFinish})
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
	for _, tc := range append([]struct{ name, cluster string }{{"", ""}}, targets...) {
		s := generate(t)
		values := []any{kube(t, s).Accepted}
		if tc.name != "" {
			if err := begin(&s, tc.name, tc.cluster, now); err != nil {
				t.Fatal(err)
			}
			r := s.RotationOf(tc.cluster)
			values = []any{kube(t, s).Accepted, r, *r}
		}
		k := kube(t, s)
		ck := k.CA
		values = append(values, s, k, ck, &ck, *s.Clusters["lab"], *s.Clusters["lab"].Materials["encryptionKey"], *s.Clusters["lab"].Materials["serviceAccountKey"], s.Clusters["lab"].NodeCA)
		secrets := []string{string(s.RecoverySecret), hex.EncodeToString(s.RecoverySecret), base64.StdEncoding.EncodeToString(s.RecoverySecret)}
		if r := s.Rotation; r != nil && r.OSCA != nil {
			secrets = append(secrets, r.OSCA.Key)
		}
		for _, m := range append([]*Material{&s.Clusters["lab"].NodeCA}, slices.Collect(maps.Values(s.Clusters["lab"].Materials))...) {
			if m.Next != nil {
				secrets = append(secrets, m.Next.Key, string(m.Next.Value))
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
						t.Errorf("%q: %s of %T holds a secret: %s", tc.name, format, value, out)
					}
				}
				if strings.Contains(out, "PRIVATE KEY") {
					t.Errorf("%q: %s of %T holds a key: %s", tc.name, format, value, out)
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
	if err := begin(&s, TargetOSCA, "", now); err != nil {
		t.Fatal(err)
	}
	if s.ClientCA() != s.OSCA {
		t.Error("client files come from the new OS CA before every node accepts it")
	}
	if err := s.RecordApplied("", now); err != nil {
		t.Fatal(err)
	}
	if s.ClientCA() != *s.Rotation.OSCA {
		t.Error("client files do not come from the new OS CA once every node accepts it")
	}
	if kubeconfigCA(s) != kube(t, s).CA {
		t.Error("a rotation of the OS CA changes what kubeconfigs come from")
	}

	k := generate(t)
	addDeclared(t, &k, "edge", "kubernetes", kubernetesDeclarations())
	if err := begin(&k, "cas", "lab", now); err != nil {
		t.Fatal(err)
	}
	if kubeconfigCA(k) != kube(t, k).CA {
		t.Error("kubeconfigs come from the new CA before every node accepts it")
	}
	if err := k.RecordApplied("lab", now); err != nil {
		t.Fatal(err)
	}
	if edge, err := k.KubeconfigCA("edge"); err != nil || edge != k.Clusters["edge"].Materials["ca"].Current.CertKey() {
		t.Errorf("kubeconfigs of another cluster come from the rotated cluster's CA: %v", err)
	}
	if kubeconfigCA(k) != k.Clusters["lab"].Materials["ca"].Next.CertKey() || k.ClientCA() != k.OSCA {
		t.Error("once every node accepts the new Kubernetes CA, kubeconfigs do not come from it alone")
	}
	// An operation's leaves come from a material's new value as kubeconfigs do.
	lab := k.Clusters["lab"].Materials
	for material, want := range map[string]pki.CertKey{"ca": lab["ca"].Next.CertKey(), "etcdCA": lab["etcdCA"].Next.CertKey()} {
		if got, err := k.IssuerOf("lab", material); err != nil || got != want {
			t.Errorf("IssuerOf(lab, %s) is not the new value: %v", material, err)
		}
	}
	if got, err := k.IssuerOf("edge", "ca"); err != nil || got != k.Clusters["edge"].Materials["ca"].Current.CertKey() {
		t.Errorf("IssuerOf(edge, ca) is not the current value: %v", err)
	}
	if _, err := k.IssuerOf("lab", "serviceAccountKey"); err == nil || err.Error() != "clusters.lab.materials.serviceAccountKey is signing-key, not x509-ca" {
		t.Errorf("IssuerOf of a signing key: %v", err)
	}
}

// A CA the file holds that is no root, as one given by hand, is refused before the rotation
// begins: the switch would accept it as an old root.
func TestBeginRotationRefusesACAThatIsNoRoot(t *testing.T) {
	s := generate(t)
	intermediate, err := pki.NewNodeCA(s.OSCA, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	d := &materials.Declarations{Materials: map[string]materials.Material{"replicationCA": {Type: materials.X509CA, Subject: &materials.Subject{CommonName: "r"}, Algorithm: "ecdsa-p256", Lifetime: "5y"}}}
	addDeclared(t, &s, "db", "", d)
	s.Clusters["db"].Materials["replicationCA"].Current = Value{Certificate: intermediate.Certificate, Key: intermediate.Key}
	err = s.BeginRotation(Target{Cluster: "db", Name: "replicationCA"}, d, now)
	if err == nil || !strings.Contains(err.Error(), "the current CA cannot be accepted after the switch") || s.Clusters["db"].Rotation != nil {
		t.Errorf("BeginRotation = %v", err)
	}
}
