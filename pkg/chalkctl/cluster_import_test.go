package chalkctl

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet/kube"
	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	secretsourcekube "github.com/chalkos-dev/chalkos/pkg/sdk/secretsource/kube"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// importFleetYAML is the test cluster lab with its image in a registry and a file of a Secret
// document, whose values import moves into a Secret.
const importFleetYAML = `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: lab}
spec:
  images:
    test-metal: {source: {oci: "registry.example/test-metal@sha256:9c0e2a1f9c0e2a1f9c0e2a1f9c0e2a1f9c0e2a1f9c0e2a1f9c0e2a1f9c0e2a1f"}}
  files: [cluster.yaml, bgp.yaml]
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: lab}
spec:
  clusterRef: {name: lab}
  imageName: test-metal
  machines:
    n1: {address: 10.0.0.11, files: [nodes/n1.yaml]}
`

// bgpSecret is the Secret document of bgp.yaml with the spec given.
const bgpSecret = "apiVersion: chalkos.dev/v1alpha1\nkind: Secret\nmetadata: {name: bgp}\n"

// importApp is a test app with importFleetYAML, its Secret document, and a fake API server whose
// fake controller reads n1 as behaving.
func importApp(t *testing.T, n1 nodeBehaviour) (*testApp, *fakeKube) {
	t.Helper()
	ta := newTestApp(t)
	writeFile(t, ta.fleetFile, importFleetYAML)
	writeFile(t, filepath.Join(ta.dir, "bgp.yaml"), bgpSecret+"spec:\n  data: {password: example-password}\n")
	fk := newFakeKube(map[string]nodeBehaviour{"n1": n1})
	ta.kube = func(kube.Location) (client.Client, error) { return fk, nil }
	ta.pollInterval = time.Second
	return ta, fk
}

// importArgs are the arguments of an import of lab into kubernetes://admin@lab/chalkos.
func importArgs(ta *testApp, extra ...string) []string {
	return append([]string{"cluster", "import", "-c", "lab", "--file", ta.fleetFile, "--to", "kubernetes://admin@lab/chalkos"}, extra...)
}

// behaving is a node the controller reads running what the objects give it.
var behaving = nodeBehaviour{running: "sha256:51aa", desired: "sha256:51aa", root: "9c0e2a1f"}

func TestClusterImportHandsTheClusterOver(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		ta, fk := importApp(t, behaving)
		defer fk.start(t.Context())()
		if err := ta.run(t.Context(), importArgs(ta)); err != nil {
			t.Fatalf("%v\n%s%s", err, ta.stdout, ta.stderr)
		}
		var c v1.Cluster
		if err := fk.Get(t.Context(), client.ObjectKey{Namespace: "chalkos", Name: "lab"}, &c); err != nil || c.Spec.Paused {
			t.Fatalf("Cluster %+v, %v: want it unpaused", c.Spec, err)
		}
		var store corev1.Secret
		if err := fk.Get(t.Context(), client.ObjectKey{Namespace: "chalkos", Name: "lab-secrets"}, &store); err != nil || store.Type != secretsourcekube.StoreType {
			t.Fatalf("store %+v, %v", store, err)
		}
		assertValue(t, fk, "example-password")
		rec, err := engine.ReadRecord(filepath.Join(ta.dir, "runs"), "lab")
		if err != nil || rec == nil || rec.Handover == nil || rec.Handover.To != "kubernetes://admin@lab/chalkos" {
			t.Fatalf("record %+v, %v", rec, err)
		}
		for _, want := range []string{
			"read cluster lab of ", "1 machine, 3 MachineConfigs, image test-metal",
			"no run yet", "created in namespace chalkos of context admin@lab", "Secret lab-bgp-values", "1 value",
			"n1  name ✓  image 9c0e2a1f ✓  config sha256:51aa = desired  trust 1  UpToDate",
			"no drift: unpaused Cluster lab", "handover: ", "store version",
		} {
			if !strings.Contains(ta.stdout.String(), want) {
				t.Errorf("stdout has no %q:\n%s", want, ta.stdout)
			}
		}

		// The files now belong to the controller: a command that runs the cluster is refused.
		ta.stdout.Reset()
		if err := ta.run(t.Context(), ta.args([]string{"node", "reboot", "n1", "-c", "lab"}, "127.0.0.1:1")); err == nil || !strings.Contains(err.Error(), "is run by the chalkos controller") {
			t.Fatalf("reboot after the import: %v", err)
		}
		// So is a second import.
		if err := ta.run(t.Context(), importArgs(ta)); err == nil || !strings.Contains(err.Error(), "it is imported already") {
			t.Fatalf("a second import: %v", err)
		}
	})
}

// An import of files an export wrote names the record's fence and where the cluster came back
// from, not "no run yet".
func TestClusterImportSaysTheExportedRecord(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		ta, fk := importApp(t, behaving)
		defer fk.start(t.Context())()
		saveRecord(t, ta, &engine.Record{APIVersion: engine.APIVersion, Cluster: "lab",
			Fence:    engine.RecordFence{Cluster: "lab", Generation: 6, Executor: "controller/chalkos-controller-0"},
			Handover: &engine.Handover{From: "kubernetes://admin@lab/chalkos", At: time.Date(2026, 12, 10, 16, 23, 31, 0, time.UTC)}})
		if err := ta.run(t.Context(), importArgs(ta)); err != nil {
			t.Fatalf("%v\n%s%s", err, ta.stdout, ta.stderr)
		}
		if want := "no run since the cluster came back from kubernetes://admin@lab/chalkos (fence lab/6)"; !strings.Contains(ta.stdout.String(), want) {
			t.Errorf("stdout has no %q:\n%s", want, ta.stdout)
		}
	})
}

// assertValue checks that the Secret lab-bgp-values holds the BGP password as want.
func assertValue(t *testing.T, fk *fakeKube, want string) {
	t.Helper()
	var values corev1.Secret
	if err := fk.Get(t.Context(), client.ObjectKey{Namespace: "chalkos", Name: "lab-bgp-values"}, &values); err != nil || string(values.Data["bgp.password"]) != want {
		t.Fatalf("Secret lab-bgp-values %v, %v; want bgp.password %q", values.Data, err, want)
	}
}

// The values of age:// and sops:// sources are read with chalkctl's own resolver.
func TestClusterImportReadsSecretSources(t *testing.T) {
	for _, c := range []struct {
		name, source string
		setup        func(t *testing.T, ta *testApp)
	}{
		{"age", "age://./bgp.json.age#/bgp/password", func(t *testing.T, ta *testApp) {
			key, err := age.GenerateX25519Identity()
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(ta.dir, ".config", "sops", "age", "keys.txt"), key.String()+"\n")
			var ciphertext bytes.Buffer
			w, err := age.Encrypt(&ciphertext, key.Recipient())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte(`{"bgp": {"password": "example-password"}}`)); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(ta.dir, "bgp.json.age"), ciphertext.String())
		}},
		{"sops", "sops://./bgp.enc.json#/bgp/password", func(t *testing.T, ta *testApp) {
			// sops decrypt <file> prints the file, which holds plaintext here.
			writeFile(t, filepath.Join(ta.dir, "bgp.enc.json"), `{"bgp": {"password": "example-password"}}`)
			writeFile(t, filepath.Join(ta.dir, "bin", "sops"), "#!/bin/sh\ncat \"$2\"\n")
			if err := os.Chmod(filepath.Join(ta.dir, "bin", "sops"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", filepath.Join(ta.dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			testwait.Bubble(t, func(t *testing.T) {
				ta, fk := importApp(t, behaving)
				writeFile(t, filepath.Join(ta.dir, "bgp.yaml"), bgpSecret+"spec:\n  sources: {password: '"+c.source+"'}\n")
				c.setup(t, ta)
				defer fk.start(t.Context())()
				if err := ta.run(t.Context(), importArgs(ta)); err != nil {
					t.Fatalf("%v\n%s%s", err, ta.stdout, ta.stderr)
				}
				assertValue(t, fk, "example-password")
			})
		})
	}
}

// On drift import releases and deletes what it created, and the run record stays as it was.
func TestClusterImportCleansUpOnDrift(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		ta, fk := importApp(t, nodeBehaviour{running: "sha256:51aa", desired: "sha256:0be4", root: "9c0e2a1f", drift: "ConfigDrift"})
		defer fk.start(t.Context())()
		err := ta.run(t.Context(), importArgs(ta))
		if err == nil || !strings.Contains(err.Error(), "the controller would deliver config to n1") || !strings.Contains(err.Error(), "chalkctl config apply -c lab") {
			t.Fatalf("err %v", err)
		}
		if !strings.Contains(err.Error(), "released and deleted what the import created") {
			t.Errorf("err %v", err)
		}
		if !strings.Contains(ta.stdout.String(), "config sha256:51aa ≠ desired sha256:0be4  trust 1  ConfigDrift") {
			t.Errorf("stdout:\n%s", ta.stdout)
		}
		assertNothingLeft(t, fk)
		if rec, _ := engine.ReadRecord(filepath.Join(ta.dir, "runs"), "lab"); rec != nil && rec.Handover != nil {
			t.Fatalf("a handover was written: %+v", rec.Handover)
		}
	})
}

// A node the controller does not reach keeps the wait going until --timeout, and the error carries
// what the Machine's Ready condition says.
func TestClusterImportCleansUpOnTimeout(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		ta, fk := importApp(t, nodeBehaviour{unreachable: "dial tcp 10.0.0.11:50000: i/o timeout"})
		defer fk.start(t.Context())()
		err := ta.run(t.Context(), importArgs(ta, "--timeout", "2m"))
		if err == nil || !strings.Contains(err.Error(), "the controller did not read n1 within 2m") || !strings.Contains(err.Error(), "10.0.0.11 port 50000") {
			t.Fatalf("err %v", err)
		}
		if !strings.Contains(ta.stdout.String(), "n1  Unreachable: dial tcp 10.0.0.11:50000: i/o timeout") {
			t.Errorf("stdout:\n%s", ta.stdout)
		}
		assertNothingLeft(t, fk)
	})
}

// A controller that does not know release leaves the cleanup to the operator, with the objects to
// delete.
func TestClusterImportCleanupWithoutRelease(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		ta, fk := importApp(t, nodeBehaviour{running: "sha256:51aa", desired: "sha256:0be4", root: "9c0e2a1f", drift: "ConfigDrift"})
		fk.noRelease = true
		defer fk.start(t.Context())()
		err := ta.run(t.Context(), importArgs(ta))
		if err == nil || !strings.Contains(err.Error(), "the cleanup failed") || !strings.Contains(err.Error(), "-n chalkos delete secret/lab-bgp-values") || !strings.Contains(err.Error(), "cluster/lab") {
			t.Fatalf("err %v", err)
		}
	})
}

func assertNothingLeft(t *testing.T, fk *fakeKube) {
	t.Helper()
	for _, l := range []client.ObjectList{&v1.ClusterList{}, &v1.MachinePoolList{}, &v1.MachineList{}, &v1.MachineConfigList{}, &corev1.SecretList{}} {
		if err := fk.List(t.Context(), l); err != nil || apimeta.LenList(l) != 0 {
			t.Errorf("%T left: %d, %v", l, apimeta.LenList(l), err)
		}
	}
}

func TestClusterImportRefuses(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, ta *testApp, fk *fakeKube)
		err   string
	}{
		{"a directory image", func(t *testing.T, ta *testApp, _ *fakeKube) {
			writeFile(t, ta.fleetFile, strings.Replace(importFleetYAML, `oci: "registry.example/test-metal@sha256:9c0e2a1f9c0e2a1f9c0e2a1f9c0e2a1f9c0e2a1f9c0e2a1f9c0e2a1f9c0e2a1f"`, "directory: images/test-metal", 1))
		}, "chalkbuild push layouts/test-metal"},
		{"an unfinished run", func(t *testing.T, ta *testApp, _ *fakeKube) {
			saveRecord(t, ta, &engine.Record{APIVersion: engine.APIVersion, ID: "lab-20261210-4", Cluster: "lab", Kind: engine.KindUpgrade, State: engine.Failed})
		}, "has an unfinished run, upgrade lab-20261210-4 (Failed): finish it first with chalkctl upgrade -c lab --resume"},
		{"imported already", func(t *testing.T, ta *testApp, _ *fakeKube) {
			writeHandover(t, ta)
		}, "it is imported already"},
		{"objects that exist", func(t *testing.T, _ *testApp, fk *fakeKube) {
			_ = fk.Create(t.Context(), &v1.MachineConfig{ObjectMeta: metav1.ObjectMeta{Name: "lab-cluster", Namespace: "chalkos"}})
			_ = fk.Create(t.Context(), &v1.Machine{ObjectMeta: metav1.ObjectMeta{Name: "n1", Namespace: "chalkos"}})
		}, "namespace chalkos of context admin@lab holds MachineConfig lab-cluster, Machine n1 already; delete them, or import into another namespace. A MachineConfig that clusters of the files share"},
		{"no CRD", func(t *testing.T, ta *testApp, _ *fakeKube) {
			s := runtime.NewScheme()
			_ = corev1.AddToScheme(s)
			fk := newFakeKubeOf(s, nil)
			ta.kube = func(kube.Location) (client.Client, error) { return fk, nil }
		}, "namespace chalkos of context admin@lab: the server has no kind Cluster of fleet.chalkos.dev/v1alpha1; install the chalkos controller first"},
		{"a location", func(t *testing.T, ta *testApp, _ *fakeKube) {}, "--to"},
		{"--out and --to", func(t *testing.T, ta *testApp, _ *fakeKube) {}, "[out to] were all set"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ta, fk := importApp(t, behaving)
			c.setup(t, ta, fk)
			args := importArgs(ta)
			switch c.name {
			case "a location":
				args[len(args)-1] = "admin@lab/chalkos"
			case "--out and --to":
				args = append(args, "--out", t.TempDir())
			}
			if err := ta.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), c.err) {
				t.Fatalf("err %v, want one naming %q", err, c.err)
			}
		})
	}
}

// import --out writes the objects as YAML and creates nothing: the Cluster, paused, its pool and
// MachineConfigs in <cluster>.yaml, and the Secrets, the secrets store first, in a file of its own
// that its owner alone reads.
func TestClusterImportOut(t *testing.T) {
	ta, fk := importApp(t, behaving)
	out := filepath.Join(t.TempDir(), "objects")
	args := []string{"cluster", "import", "-c", "lab", "--file", ta.fleetFile, "--out", out}
	if err := ta.run(t.Context(), args); err != nil {
		t.Fatalf("%v\n%s%s", err, ta.stdout, ta.stderr)
	}
	assertNothingLeft(t, fk)
	kinds := func(file string) []string {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		docs, err := config.Parse(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, d := range docs {
			if _, ok := d.Object["status"]; ok {
				t.Errorf("%s %s has a status", d.Kind, d.Name)
			}
			out = append(out, d.Kind+"/"+d.Name)
		}
		return out
	}
	if got, want := kinds(filepath.Join(out, "lab.yaml")), []string{"MachineConfig/lab-cluster", "MachineConfig/lab-bgp", "MachineConfig/lab-nodes-n1", "Cluster/lab", "MachinePool/lab"}; !slices.Equal(got, want) {
		t.Errorf("lab.yaml holds %v, want %v", got, want)
	}
	secrets := filepath.Join(out, "lab-secrets.yaml")
	if got, want := kinds(secrets), []string{"Secret/lab-secrets", "Secret/lab-bgp-values"}; !slices.Equal(got, want) {
		t.Errorf("lab-secrets.yaml holds %v, want %v", got, want)
	}
	if info, err := os.Stat(secrets); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("lab-secrets.yaml: %v, %v", info, err)
	}
	if !strings.Contains(ta.stderr.String(), "holds the cluster's CA keys in plaintext") || !strings.Contains(ta.stdout.String(), "no handover is recorded") {
		t.Errorf("stdout:\n%s\nstderr:\n%s", ta.stdout, ta.stderr)
	}
	if rec, _ := engine.ReadRecord(filepath.Join(ta.dir, "runs"), "lab"); rec != nil && rec.Handover != nil {
		t.Errorf("a handover was written: %+v", rec.Handover)
	}
	// The files exist now: a second --out into the directory refuses to overwrite them.
	if err := ta.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), "lab.yaml") {
		t.Errorf("a second --out: %v", err)
	}
}
