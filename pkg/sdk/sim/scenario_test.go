package sim

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The YAML and the JSON form of a scenario decode alike, with relative paths resolved against
// the file's directory.
func TestLoad(t *testing.T) {
	y, err := Load(filepath.Join("testdata", "upgrade.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	j, err := Load(filepath.Join("testdata", "upgrade.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(y, j) {
		t.Errorf("the YAML scenario\n%+v\nis not the JSON one\n%+v", y, j)
	}
	if want := filepath.Join("testdata", "db.yaml"); y.Clusters[0].Config != want {
		t.Errorf("config %s, want %s", y.Clusters[0].Config, want)
	}
	if err := y.Validate(); err != nil {
		t.Error(err)
	}
}

// Decoding is strict: an unknown field, a duplicate key, a second document, a field of the wrong
// type, a bad trigger, another apiVersion or kind.
func TestDecodeStrict(t *testing.T) {
	head := "apiVersion: sim.chalkos.dev/v1alpha1\nkind: Scenario\n"
	for _, c := range []struct{ doc, want string }{
		{head + "clusters: []\nrunz: []\n", "runz"},
		{head + "name: a\nname: b\n", "name"},
		{head + "runs:\n  - {name: r, at: rebooted db-1}\n", `no event "rebooted"`},
		{head + "runs:\n  - {name: r, flags: {maxPause: soon}}\n", "soon"},
		{head + "clusters: {}\n", "[]sim.Cluster"},
		{head + "name: a\n---\nname: b\n", "one document"},
		{"apiVersion: sim.chalkos.dev/v1\nkind: Scenario\n", "is not sim.chalkos.dev/v1alpha1"},
		{"apiVersion: sim.chalkos.dev/v1alpha1\nkind: Model\n", `"Model" is not Scenario`},
	} {
		if _, err := Decode([]byte(c.doc)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %s", c.doc, err, c.want)
		}
	}
}

// Validate names each problem with its field's path: names that do not exist, triggers that
// select what cannot happen, and incomplete runs, answers and faults.
func TestValidate(t *testing.T) {
	sc, err := Load(filepath.Join("testdata", "upgrade.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sc.Clusters[0].Nodes = append(sc.Clusters[0].Nodes, Node{Group: &Group{Name: "w%d", Count: 2}}, Node{Name: "db-1"}, Node{})
	sc.Images = append(sc.Images, Image{Name: "acmedb-2", Root: "0101"})
	sc.Runs = append(sc.Runs,
		Run{Name: "upgrade", Cluster: "lab", Kind: "upgrade", Image: "acmedb-3"},
		Run{Name: "boot", Cluster: "lab", Kind: "reboot", Nodes: []string{"w1", "w3"}, At: mustTrigger(t, "crash bob")},
		Run{Name: "odd", Cluster: "lab2", Kind: "explode"})
	sc.Hooks = append(sc.Hooks, Answer{Hook: "dran", On: "db-9", Answers: []string{"MAYBE"}, Window: Window{From: mustTrigger(t, "hook drain on w2: OK"), Lasting: 1, Until: mustTrigger(t, "run nothing paused")}})
	sc.Health = append(sc.Health, Health{Answer: "OK", Answers: []string{"OK"}})
	sc.Expect = append(sc.Expect, Expectation{}, Called("nope").On("db-9"), RunEnds("missing", "Succeeded"),
		Record("upgrade", "plan[x]", 1), Expectation{Rebooted: []string{"db-1"}, Released: []string{"db-2"}},
		Order("reboot db-1 +1s"), NotCalled("drain").Times(2), Called("drain").Reason("x"))
	sc.Faults = []Fault{{Node: "db-1", Do: "melts"}, {Node: "db-1", Do: Down, From: "carol"}, {Node: "db-2", Do: LoseAnswers}, {Node: "db-3", Do: SlowPull}}
	err = sc.Validate()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{
		"images[1].name: a second image acmedb-2",
		`images[1].root: "0101" is not 64 hex digits`,
		"clusters[0]: nodes[4]: a second node db-1",
		"clusters[0]: nodes[5]: takes name or group",
		"runs[1].name: a second run upgrade",
		"runs[1].image: no image acmedb-3",
		"runs[2].nodes: no node w3 in cluster lab",
		"runs[2].nodes: a reboot reboots one node, not 2",
		"runs[2].at: no executor bob among [boot odd upgrade]",
		`runs[3].cluster: no cluster "lab2"`,
		`runs[3].kind: "explode" is not upgrade, reboot, disrupt, deliver, rollback, rotate or bring-up`,
		`hooks[1].hook: no hook "dran" in the bundles`,
		"hooks[1].on: no node db-9",
		`hooks[1].answers[0]: "MAYBE" is not OK, RETRY, DENIED, FAILED, HANG`,
		"hooks[1]: takes lasting or until, not both",
		"hooks[1].until: no run nothing",
		"health[1]: takes answer or answers",
		`faults[0].do: "melts" is not one of`,
		"faults[1].from: no executor carol",
		"faults[2].count: loseAnswers and unreached take a count, and only they",
		"faults[3].lasting: slowPull takes how long the pull lasts",
		"expect[11]: takes one of called, notCalled",
		`expect[12]: no hook "nope" in the bundles`,
		"expect[12]: no node db-9",
		"expect[13]: no run missing",
		`expect[14].record.path: path "plan[x]": "x" is not an index`,
		"expect[15]: takes one of",
		"expect[16].order[0]: an order takes events, without delays",
		"expect[17]: times is a number from 1, of called alone",
		"expect[18]: called drain: only RunEnds takes a reason",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "w2") {
		t.Errorf("a group's node is not known:\n%v", err)
	}
	sc.Bundle = t.TempDir()
	if err := sc.Validate(); err == nil || !strings.HasPrefix(err.Error(), "bundle: ") {
		t.Errorf("a directory without a bundle: %v", err)
	}
}

func mustTrigger(t *testing.T, s string) Trigger {
	t.Helper()
	tr, err := ParseTrigger(s)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// A node's materials decode from the scenario and reach its status, in the scenario's cluster
// when they name none, each with a digest of its own when the scenario gives none.
func TestNodeMaterials(t *testing.T) {
	sc, err := Decode([]byte(`apiVersion: sim.chalkos.dev/v1alpha1
kind: Scenario
clusters:
  - name: lab
    nodes:
      - name: cp-1
        materials:
          storeVersion: 3
          materials:
            ca: {type: x509-ca, key: true, notAfter: 2036-12-01T00:00:00Z, accepted: 1}
            encryptionKey: {type: named-symmetric-key, keyName: k-3}
`))
	if err != nil {
		t.Fatal(err)
	}
	st := sc.Clusters[0].Nodes[0].Materials.status("lab")
	if st.GetCluster() != "lab" || st.GetStoreVersion() != 3 || len(st.GetMaterials()) != 2 {
		t.Fatalf("status %v", st)
	}
	ca, enc := st.GetMaterials()[0], st.GetMaterials()[1]
	if ca.GetName() != "ca" || !ca.GetKey() || ca.GetNotAfter().AsTime().Year() != 2036 || ca.GetAccepted() != 1 || !strings.HasPrefix(ca.GetDigest(), "sha256:") {
		t.Errorf("ca %v", ca)
	}
	if enc.GetKeyName() != "k-3" || enc.Key != nil || enc.GetDigest() == ca.GetDigest() {
		t.Errorf("encryptionKey %v", enc)
	}
	if (*Materials)(nil).status("lab") != nil {
		t.Error("a node without materials reports some")
	}
}
