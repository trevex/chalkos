package pki

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/pki"
)

// rotating returns secrets in the accept phase of a rotation of kind, and, switched, the same
// rotation after its switch.
func rotating(t *testing.T, kind clustersecrets.Target) (accepting, switched *clustersecrets.Secrets) {
	t.Helper()
	s := secretstest.Kubernetes(t, "lab", now)
	if err := s.BeginRotation(kind, secretstest.KubernetesDeclarations(), now); err != nil {
		t.Fatal(err)
	}
	after, err := s.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if err := after.RecordApplied(kind.Cluster, now); err != nil {
		t.Fatal(err)
	}
	if err := after.SwitchRotation(kind.Cluster); err != nil {
		t.Fatal(err)
	}
	return &s, &after
}

func fingerprints(t *testing.T, bundle string) []string {
	t.Helper()
	fps, err := pki.Fingerprints(bundle)
	if err != nil {
		t.Fatal(err)
	}
	return fps
}

// TestSharesCarryWhatIsAccepted checks that control-plane shares carry every accepted value and
// worker shares the Kubernetes and kubelet serving CAs alone, that both read back, and that their
// bundles put the issuing value first.
func TestSharesCarryWhatIsAccepted(t *testing.T) {
	accepting, switched := rotating(t, clustersecrets.Target{Cluster: "lab", Name: "cas"})
	for name, s := range map[string]*clustersecrets.Secrets{"accepting": accepting, "switched": switched} {
		k := kubeOf(t, s)
		cp, err := secretsFor(t, s, kubernetes.KindControlPlane, "cp1", now)
		if err != nil {
			t.Fatal(err)
		}
		w, err := secretsFor(t, s, kubernetes.KindWorker, "w1", now)
		if err != nil {
			t.Fatal(err)
		}
		for kind, read := range map[string]Secrets{"control plane": cp, "worker": w} {
			if err := read.Validate(read.Kind(), ""); err != nil {
				t.Fatalf("%s %s: %v", name, kind, err)
			}
			if got := fingerprints(t, read.CABundle()); !slices.Equal(got, fingerprints(t, k.CABundle())) || len(got) != 2 {
				t.Errorf("%s %s: Kubernetes CAs %v", name, kind, got)
			}
			if got := fingerprints(t, read.KubeletServingCABundle()); !slices.Equal(got, fingerprints(t, k.KubeletServingCABundle())) || len(got) != 2 {
				t.Errorf("%s %s: kubelet serving CAs %v", name, kind, got)
			}
		}
		if !slices.Equal(fingerprints(t, cp.EtcdCABundle()), fingerprints(t, k.EtcdCABundle())) || !slices.Equal(fingerprints(t, cp.FrontProxyCABundle()), fingerprints(t, k.FrontProxyCABundle())) {
			t.Errorf("%s: the control plane's etcd or front-proxy CAs differ from the secrets file's", name)
		}
		if w.Accepted == nil || len(w.Accepted.EtcdCA)+len(w.Accepted.FrontProxyCA) > 0 || w.EtcdCABundle() != "" {
			t.Errorf("%s: the worker share accepts %v", name, w.Accepted)
		}
		if issuer, _ := pki.ParseCertificate([]byte(k.CA.Certificate)); w.Kubelet != nil {
			if cert, _ := pki.ParseCertificate([]byte(w.Kubelet.Certificate)); cert.CheckSignatureFrom(issuer) != nil {
				t.Errorf("%s: the worker's kubelet certificate is not the issuing CA's", name)
			}
		}
	}

	for kind := range map[clustersecrets.Target]bool{clustersecrets.Target{Cluster: "lab", Name: "serviceAccountKey"}: true, clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}: true} {
		s, _ := rotating(t, kind)
		cp, err := secretsFor(t, s, kubernetes.KindControlPlane, "cp1", now)
		if err != nil {
			t.Fatal(err)
		}
		read := cp
		if err := read.Validate(read.Kind(), ""); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		pubs, err := read.ServiceAccountPublicKeys()
		if err != nil {
			t.Fatal(err)
		}
		want, _ := kubeOf(t, s).ServiceAccountPublicKeys()
		if !slices.Equal(pubs, want) || !slices.EqualFunc(read.EncryptionKeys(), kubeOf(t, s).EncryptionKeys(), func(a, b clustersecrets.EncryptionKey) bool {
			return a.Name == b.Name && string(a.Key) == string(b.Key)
		}) {
			t.Errorf("%s: the share's keys differ from the secrets file's", kind)
		}
	}
}

// TestShareRefusesWhatItMustNotAccept checks the shares a node refuses.
func TestShareRefusesWhatItMustNotAccept(t *testing.T) {
	accepting, _ := rotating(t, clustersecrets.Target{Cluster: "lab", Name: "cas"})
	other := secrets(t)
	for name, edit := range map[string]func(cp, w *Secrets){
		"a worker accepting an etcd CA": func(_, w *Secrets) { w.Accepted.EtcdCA = []string{other.EtcdCA.Certificate} },
		"a worker with an encryption key name": func(_, w *Secrets) {
			w.EncryptionKeyName = "chalkos-2"
		},
		"a control plane accepting its issuing CA": func(cp, _ *Secrets) { cp.Accepted.CA = []string{cp.CA.Certificate} },
		"an accepted CA holding a key":             func(cp, _ *Secrets) { cp.Accepted.CA = []string{other.CA.Certificate + other.CA.Key} },
		"two encryption keys of one name": func(cp, _ *Secrets) {
			cp.Accepted.EncryptionKeys = []clustersecrets.EncryptionKey{{Name: kubeOf(t, accepting).EncryptionKeyName, Key: other.EncryptionKey}}
		},
		"an accepted encryption key that is short": func(cp, _ *Secrets) {
			cp.Accepted.EncryptionKeys = []clustersecrets.EncryptionKey{{Name: "old", Key: []byte("short")}}
		},
	} {
		cp, err := secretsFor(t, accepting, kubernetes.KindControlPlane, "cp1", now)
		if err != nil {
			t.Fatal(err)
		}
		w, err := secretsFor(t, accepting, kubernetes.KindWorker, "w1", now)
		if err != nil {
			t.Fatal(err)
		}
		edit(&cp, &w)
		cpErr, wErr := cp.Validate(cp.Kind(), ""), w.Validate(w.Kind(), "")
		if cpErr == nil && wErr == nil {
			t.Errorf("%s: accepted", name)
		}
		for _, err := range []error{cpErr, wErr} {
			if err != nil && strings.Contains(err.Error(), "PRIVATE KEY") {
				t.Errorf("%s: the error holds a key", name)
			}
		}
	}
}

// TestControlPlaneFilesHoldBundles checks that the control plane's components get every CA and
// key accepted, the issuing one first, while their certificates come from the issuing CAs and
// the controller-manager signs with the issuing CAs alone.
func TestControlPlaneFilesHoldBundles(t *testing.T) {
	accepting, switched := rotating(t, clustersecrets.Target{Cluster: "lab", Name: "cas"})
	for name, s := range map[string]*clustersecrets.Secrets{"accepting": accepting, "switched": switched} {
		k := kubeOf(t, s)
		cp, _ := secretsFor(t, s, kubernetes.KindControlPlane, "cp1", now)
		files, err := ControlPlane(cp, testCluster(), testNode, now)
		if err != nil {
			t.Fatal(err)
		}
		for file, bundle := range map[string]string{FileCA: k.CABundle(), FileFrontProxyCA: k.FrontProxyCABundle(), FileEtcdCA: k.EtcdCABundle(), FileKubeletServingCA: k.KubeletServingCABundle()} {
			if got := fingerprints(t, string(files[file])); !slices.Equal(got, fingerprints(t, bundle)) || len(got) != 2 {
				t.Errorf("%s: %s holds %v", name, file, got)
			}
		}
		if string(files[FileCASigning]) != k.CA.Certificate || string(files[FileKubeletServingCASigning]) != k.KubeletServingCA.Certificate ||
			string(files[FileKubeletServingCAKey]) != k.KubeletServingCA.Key {
			t.Errorf("%s: the controller-manager does not sign with the issuing CAs alone", name)
		}
		for file, ca := range map[string]pki.CertKey{FileAPIServer: k.CA, FileEtcdServer: k.EtcdCA, FileFrontProxyClient: k.FrontProxyCA} {
			issuer, _ := pki.ParseCertificate([]byte(ca.Certificate))
			if leaf(t, files, file).CheckSignatureFrom(issuer) != nil {
				t.Errorf("%s: %s is not the issuing CA's", name, file)
			}
		}
		for _, file := range Kubeconfigs {
			var kc struct {
				Clusters []struct {
					Cluster struct {
						CA []byte `json:"certificate-authority-data"`
					} `json:"cluster"`
				} `json:"clusters"`
			}
			if err := json.Unmarshal(files[file], &kc); err != nil {
				t.Fatal(err)
			}
			if string(kc.Clusters[0].Cluster.CA) != k.CABundle() {
				t.Errorf("%s: %s does not trust both CAs", name, file)
			}
		}
	}

	_, switchedKey := rotating(t, clustersecrets.Target{Cluster: "lab", Name: "serviceAccountKey"})
	cp, _ := secretsFor(t, switchedKey, kubernetes.KindControlPlane, "cp1", now)
	files, err := ControlPlane(cp, testCluster(), testNode, now)
	if err != nil {
		t.Fatal(err)
	}
	pubs, _ := kubeOf(t, switchedKey).ServiceAccountPublicKeys()
	if string(files[FileServiceAccountPub]) != strings.Join(pubs, "") || len(pubs) != 2 || string(files[FileServiceAccountKey]) != kubeOf(t, switchedKey).ServiceAccountKey {
		t.Error("the API server does not accept both service-account keys, or signs with another")
	}

	acceptingEnc, switchedEnc := rotating(t, clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"})
	for name, s := range map[string]*clustersecrets.Secrets{"accepting": acceptingEnc, "switched": switchedEnc} {
		cp, _ := secretsFor(t, s, kubernetes.KindControlPlane, "cp1", now)
		files, err := ControlPlane(cp, testCluster(), testNode, now)
		if err != nil {
			t.Fatal(err)
		}
		keys, err := ParseEncryptionConfig(files[FileEncryptionConfig])
		if err != nil {
			t.Fatal(err)
		}
		var got, want []string
		for _, key := range keys {
			got = append(got, key.Name+"="+key.Fingerprint())
		}
		for _, key := range kubeOf(t, s).EncryptionKeys() {
			want = append(want, key.Name+"="+key.Fingerprint())
		}
		if !slices.Equal(got, want) || len(got) != 2 {
			t.Errorf("%s: the encryption configuration's keys are %v, want %v", name, got, want)
		}
	}
	if _, err := ParseEncryptionConfig([]byte(`{"secret": "c2VjcmV0"`)); err == nil || strings.Contains(err.Error(), "c2Vj") {
		t.Errorf("a broken configuration: %v", err)
	}
}
