package chalkctl

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/fleet/kube"
	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// exportArgs are the arguments of an export of lab from kubernetes://admin@lab/chalkos to out.
func exportArgs(out string, extra ...string) []string {
	return append([]string{"cluster", "export", "-c", "lab", "--from", "kubernetes://admin@lab/chalkos", "--out", out}, extra...)
}

// exportApp is importApp of a behaving node whose address refuses connections at once, so the
// export's look at the nodes' fences finds none without waiting.
func exportApp(t *testing.T) (*testApp, *fakeKube) {
	t.Helper()
	ta, fk := importApp(t, behaving)
	writeFile(t, ta.fleetFile, strings.Replace(importFleetYAML, "address: 10.0.0.11", "address: \"127.0.0.1:1\"", 1))
	return ta, fk
}

// filesVersion is the version of the config the cluster files give node, the values of their
// Secret documents read by r.
func filesVersion(t *testing.T, file, node string, r secretsource.Resolver) string {
	t.Helper()
	docs, err := fleet.Load(t.Context(), file, fleet.Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := docs.Cluster("lab")
	if err != nil {
		t.Fatal(err)
	}
	nc, err := c.Node(node)
	if err != nil {
		t.Fatal(err)
	}
	resolved, _, err := secretsource.Resolve(nc, r, false)
	if err != nil {
		t.Fatal(err)
	}
	e, err := config.Encode(resolved.Documents)
	if err != nil {
		t.Fatal(err)
	}
	return e.Version
}

// setRun writes the Cluster's status.run.
func setRun(t *testing.T, fk *fakeKube, run *v1.ClusterRun) {
	t.Helper()
	var c v1.Cluster
	if err := fk.Get(t.Context(), client.ObjectKey{Namespace: "chalkos", Name: "lab"}, &c); err != nil {
		t.Fatal(err)
	}
	c.Status.Run = run
	if err := fk.Status().Update(t.Context(), &c); err != nil {
		t.Fatal(err)
	}
}

// Export of an imported cluster pauses and releases it and writes files that build every node
// with the config version the controller wants, the secrets at the store's version, the values,
// and a run record with the controller's fence and the handover from the location; the objects
// stay.
func TestClusterExportBringsTheClusterBack(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		ta, fk := exportApp(t)
		v := filesVersion(t, ta.fleetFile, "n1", nil)
		fk.nodes["n1"] = nodeBehaviour{running: v, desired: v, root: "9c0e2a1f"}
		defer fk.start(t.Context())()
		if err := ta.run(t.Context(), importArgs(ta)); err != nil {
			t.Fatalf("%v\n%s%s", err, ta.stdout, ta.stderr)
		}
		setRun(t, fk, &v1.ClusterRun{ID: "lab-20261211-71", Kind: "deliver", State: "Succeeded", Fence: "lab/71", Executor: "controller/chalkos-controller-7d9f/lab"})
		ta.stdout.Reset()
		out := filepath.Join(t.TempDir(), "lab-files")
		if err := ta.run(t.Context(), exportArgs(out, "--plaintext")); err != nil {
			t.Fatalf("%v\n%s%s", err, ta.stdout, ta.stderr)
		}
		// Read as chalkctl reads them, the values from values.json.
		if got := filesVersion(t, filepath.Join(out, "chalkos.yaml"), "n1", &secretSources{ctx: t.Context(), app: ta.app}); got != v {
			t.Errorf("n1: version %s from the exported files, want %s", got, v)
		}
		data, err := os.ReadFile(filepath.Join(out, "values.json"))
		if err != nil || !strings.Contains(string(data), `"password": "example-password"`) {
			t.Errorf("values.json %s, %v", data, err)
		}
		var secrets map[string]any
		if data, err := os.ReadFile(filepath.Join(out, "lab.json")); err != nil || json.Unmarshal(data, &secrets) != nil || secrets["cluster"] != "lab" {
			t.Errorf("lab.json %s, %v", data, err)
		}
		rec, err := engine.ReadRecord(filepath.Join(out, "runs"), "lab")
		if err != nil || rec == nil || rec.Fence.Generation != 71 || rec.Fence.Executor != "controller/chalkos-controller-7d9f/lab" ||
			rec.Handover == nil || rec.Handover.From != "kubernetes://admin@lab/chalkos" || rec.Handover.To != "" {
			t.Fatalf("record %+v, %v", rec, err)
		}
		var c v1.Cluster
		if err := fk.Get(t.Context(), client.ObjectKey{Namespace: "chalkos", Name: "lab"}, &c); err != nil || !c.Spec.Paused || c.Annotations[v1.AnnotationRelease] != "true" {
			t.Fatalf("Cluster %+v, %v: want it paused and released", c.ObjectMeta, err)
		}
		for _, want := range []string{
			"paused Cluster lab; no run is active (last: deliver lab-20261211-71, Succeeded)",
			"released Cluster lab",
			"Cluster lab, MachinePool lab (1 inline machine), 3 MachineConfigs",
			"1 value of Secret documents, named as file:// sources",
			"fence lab/71, handed over from kubernetes://admin@lab/chalkos",
			"image test-metal: registry.example/test-metal@sha256:9c9c",
			"kubectl --context admin@lab -n chalkos delete cluster/lab machinepool/lab machineconfig/lab-bgp machineconfig/lab-cluster machineconfig/lab-nodes-n1 secret/lab-bgp-values secret/lab-secrets",
		} {
			if !strings.Contains(ta.stdout.String(), want) {
				t.Errorf("stdout has no %q:\n%s", want, ta.stdout)
			}
		}
	})
}

// Export of age-encrypted files says whom it encrypted them to.
func TestClusterExportEncrypts(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		ta, fk := exportApp(t)
		v := filesVersion(t, ta.fleetFile, "n1", nil)
		fk.nodes["n1"] = nodeBehaviour{running: v, desired: v, root: "9c0e2a1f"}
		defer fk.start(t.Context())()
		if err := ta.run(t.Context(), importArgs(ta)); err != nil {
			t.Fatalf("%v\n%s%s", err, ta.stdout, ta.stderr)
		}
		recipient := "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"
		out := filepath.Join(t.TempDir(), "lab-files")
		if err := ta.run(t.Context(), exportArgs(out, "--recipient", recipient)); err != nil {
			t.Fatalf("%v\n%s%s", err, ta.stdout, ta.stderr)
		}
		for _, f := range []string{"lab.age", "values.age"} {
			data, err := os.ReadFile(filepath.Join(out, f))
			if err != nil || !strings.HasPrefix(string(data), "age-encryption.org/v1") {
				t.Errorf("%s is not age-encrypted: %v", f, err)
			}
		}
		if !strings.Contains(ta.stdout.String(), "encrypted "+filepath.Join(out, "lab.age")+" to "+recipient) {
			t.Errorf("stdout:\n%s", ta.stdout)
		}
	})
}

func TestClusterExportRefuses(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, fk *fakeKube)
		err   string
	}{
		{"an unfinished run", func(t *testing.T, fk *fakeKube) {
			setRun(t, fk, &v1.ClusterRun{ID: "lab-20261211-72", Kind: "upgrade", State: "Failed", Fence: "lab/72"})
		}, "Cluster lab has an unfinished run, upgrade lab-20261211-72 (Failed): let it end, or give it up with\n    kubectl --context admin@lab -n chalkos annotate cluster lab fleet.chalkos.dev/abandon-run=lab-20261211-72"},
		{"a running Operation", func(t *testing.T, fk *fakeKube) {
			op := &v1.Operation{ObjectMeta: metav1.ObjectMeta{Name: "lab-ca", Namespace: "chalkos"}, Spec: v1.OperationSpec{ClusterRef: v1.LocalRef{Name: "lab"}},
				Status: v1.OperationStatus{Phase: v1.OperationRunning}}
			if err := fk.Create(t.Context(), op); err != nil {
				t.Fatal(err)
			}
		}, "the Operation lab-ca of cluster lab is running"},
		{"a waiting Operation", func(t *testing.T, fk *fakeKube) {
			op := &v1.Operation{ObjectMeta: metav1.ObjectMeta{Name: "n1-remove", Namespace: "chalkos"}, Spec: v1.OperationSpec{ClusterRef: v1.LocalRef{Name: "lab"}},
				Status: v1.OperationStatus{Phase: v1.OperationPending}}
			if err := fk.Create(t.Context(), op); err != nil {
				t.Fatal(err)
			}
		}, "the Operation n1-remove of cluster lab waits to run"},
		{"a Machine of a Provision", func(t *testing.T, fk *fakeKube) {
			m := &v1.Machine{ObjectMeta: metav1.ObjectMeta{Name: "lab-workers-7xk2p", Namespace: "chalkos", Labels: map[string]string{"fleet.chalkos.dev/provision": "lab-workers"}},
				Spec: v1.MachineSpec{ClusterRef: v1.LocalRef{Name: "lab"}, PoolRef: v1.LocalRef{Name: "lab"}}}
			if err := fk.Create(t.Context(), m); err != nil {
				t.Fatal(err)
			}
		}, "exports clusters without Provisions for now; Machine lab-workers-7xk2p was made by the Provision lab-workers"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ta, fk := exportApp(t)
			if err := fk.Create(t.Context(), &v1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "lab", Namespace: "chalkos"}}); err != nil {
				t.Fatal(err)
			}
			c.setup(t, fk)
			if err := ta.run(t.Context(), exportArgs(filepath.Join(t.TempDir(), "out"), "--plaintext")); err == nil || !strings.Contains(err.Error(), c.err) {
				t.Fatalf("err %v, want one naming %q", err, c.err)
			}
			var cl v1.Cluster
			if err := fk.Get(t.Context(), client.ObjectKey{Namespace: "chalkos", Name: "lab"}, &cl); err != nil || cl.Spec.Paused {
				t.Fatalf("Cluster %+v, %v: want it unpaused", cl.Spec, err)
			}
		})
	}
}

// Export refuses an --out with files in it, and wants --recipient or --plaintext.
func TestClusterExportFlags(t *testing.T) {
	ta, _ := exportApp(t)
	full := t.TempDir()
	writeFile(t, filepath.Join(full, "chalkos.yaml"), "")
	if err := ta.run(t.Context(), exportArgs(full, "--plaintext")); err == nil || !strings.Contains(err.Error(), "is not empty") {
		t.Errorf("a full --out: %v", err)
	}
	if err := ta.run(t.Context(), exportArgs(t.TempDir())); err == nil || !strings.Contains(err.Error(), "--recipient (one or more) or --plaintext") {
		t.Errorf("neither --recipient nor --plaintext: %v", err)
	}
}

// An --out without a parent directory and a malformed --recipient are refused before the Cluster
// is paused.
func TestClusterExportRefusesBeforePausing(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		err  string
	}{
		{"a missing parent of --out", exportArgs(filepath.Join(t.TempDir(), "missing", "out"), "--plaintext"), "no such file or directory"},
		{"a malformed --recipient", exportArgs(filepath.Join(t.TempDir(), "out"), "--recipient", "age1nope"), "--recipient"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ta, fk := exportApp(t)
			if err := fk.Create(t.Context(), &v1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "lab", Namespace: "chalkos"}}); err != nil {
				t.Fatal(err)
			}
			if err := ta.run(t.Context(), c.args); err == nil || !strings.Contains(err.Error(), c.err) {
				t.Fatalf("err %v, want one naming %q", err, c.err)
			}
			var cl v1.Cluster
			if err := fk.Get(t.Context(), client.ObjectKey{Namespace: "chalkos", Name: "lab"}, &cl); err != nil || cl.Spec.Paused {
				t.Fatalf("Cluster %+v, %v: want it unpaused", cl.Spec, err)
			}
		})
	}
}

// The delete command names the Endpoint objects by their full resource name, which kubectl does
// not take for its core Endpoints, and a plaintext export without values warns of the secrets
// file alone.
func TestClusterExportSaysEndpoints(t *testing.T) {
	ta, _ := exportApp(t)
	loc, err := kube.ParseLocation("kubernetes://admin@lab/chalkos")
	if err != nil {
		t.Fatal(err)
	}
	x := export{
		flags: clusterExportFlags{out: "out", plaintext: true}, loc: loc,
		objs: kube.Objects{
			Cluster:   v1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "lab"}},
			Endpoints: []v1.Endpoint{{ObjectMeta: metav1.ObjectMeta{Name: "lab-api"}}},
		},
		rec:         &engine.Record{},
		secretsFile: "lab.json", valuesFile: "values.json", valuesURI: "file://values.json",
	}
	ta.sayExported(x, "lab-secrets")
	if want := "kubectl --context admin@lab -n chalkos delete cluster/lab endpoints.fleet.chalkos.dev/lab-api secret/lab-secrets\n"; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("stdout has no %q:\n%s", want, ta.stdout)
	}
	if want := "warning: " + filepath.Join("out", "lab.json") + " holds the cluster's secrets unencrypted"; !strings.Contains(ta.stderr.String(), want) {
		t.Errorf("stderr has no %q:\n%s", want, ta.stderr)
	}
}

// Files that would give a node another config than the controller wants are not written.
func TestClusterExportChecksTheFiles(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		ta, fk := exportApp(t)
		defer fk.start(t.Context())()
		if err := ta.run(t.Context(), importArgs(ta)); err != nil {
			t.Fatalf("%v\n%s%s", err, ta.stdout, ta.stderr)
		}
		out := filepath.Join(t.TempDir(), "lab-files")
		err := ta.run(t.Context(), exportArgs(out, "--plaintext"))
		if err == nil || !strings.Contains(err.Error(), "a bug of chalkctl") || !strings.Contains(err.Error(), "the controller wants sha256:51aa") ||
			!strings.Contains(err.Error(), "stays paused and released") {
			t.Fatalf("err %v", err)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Errorf("%s was written: %v", out, err)
		}
	})
}

// Export's run record takes the newest fence of the cluster its nodes hold, as one a break-glass
// command with --take-over left after the controller's last run, and keeps the controller's when
// the nodes hold none newer or it cannot read their fences.
func TestClusterExportTakesTheNodesFence(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, nil)
	addr := ta.startNode(t, s)
	writeFile(t, ta.fleetFile, strings.Replace(testFleetYAML, "10.0.0.11", addr, 1))
	raiseAs(t, ta, addr, "lab", 6)
	x := &export{secrets: ta.secrets, objs: kube.Objects{Cluster: v1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "lab"}}}}
	docs, fc, err := ta.loadExport(t.Context(), filepath.Dir(ta.fleetFile), x)
	if err != nil {
		t.Fatal(err)
	}
	controller := engine.RecordFence{Cluster: "lab", Generation: 5, Executor: "controller/chalkos-controller-7d9f/lab"}
	x.rec = &engine.Record{Fence: controller}
	ta.raiseToNodes(t.Context(), docs, fc, x)
	if want := (engine.RecordFence{Cluster: "lab", Generation: 6, Executor: "chalkctl/alice@x1#3f9a"}); x.rec.Fence != want {
		t.Errorf("fence %+v, want %+v", x.rec.Fence, want)
	}
	if want := "n1 accepted fence lab/6 from chalkctl/alice@x1#3f9a after the controller's last fence lab/5; the run record takes it\n"; ta.stdout.String() != want {
		t.Errorf("stdout = %q, want %q", ta.stdout, want)
	}

	ta.stdout.Reset()
	controller.Generation = 7
	x.rec = &engine.Record{Fence: controller}
	ta.raiseToNodes(t.Context(), docs, fc, x)
	if x.rec.Fence != controller || ta.stdout.Len() != 0 {
		t.Errorf("a newer controller fence: %+v, stdout %q", x.rec.Fence, ta.stdout)
	}

	// Secrets that issue no certificate, as with an expired cluster CA, read no fence: the record
	// keeps the controller's, and the export says so and goes on.
	controller.Generation = 5
	x.rec, x.secrets = &engine.Record{Fence: controller}, clustersecrets.Secrets{}
	ta.raiseToNodes(t.Context(), docs, fc, x)
	if x.rec.Fence != controller || !strings.Contains(ta.stderr.String(), "the run record keeps the controller's fence lab/5, which may be older than a fence the nodes accepted") {
		t.Errorf("without credentials: %+v, stderr %q", x.rec.Fence, ta.stderr)
	}
}
