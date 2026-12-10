package kube_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource/kube"
)

func storeClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	s := runtime.NewScheme()
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).Build()
}

// cluster is the Cluster prod of the namespace site; secretRef, when set, names its Secret.
func cluster(secretRef string) *v1.Cluster {
	c := &v1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "prod", Namespace: "site"}}
	if secretRef != "" {
		c.Spec.Secrets = &v1.SecretsSource{SecretRef: &v1.LocalRef{Name: secretRef}}
	}
	return c
}

// encoded is the secrets file of a cluster of the name at store version 1.
func encoded(t *testing.T, name string) []byte {
	t.Helper()
	s := secretstest.Cluster(t, name, time.Now())
	s.StoreVersion = 1
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestStoreName(t *testing.T) {
	if got := kube.StoreName(cluster("")); got != "prod-secrets" || !kube.Managed(cluster("")) {
		t.Errorf("StoreName = %s, Managed = %v", got, kube.Managed(cluster("")))
	}
	if got := kube.StoreName(cluster("vault-prod")); got != "vault-prod" || kube.Managed(cluster("vault-prod")) {
		t.Errorf("StoreName = %s, Managed = %v", got, kube.Managed(cluster("vault-prod")))
	}
}

// CreateStore creates the managed store at store version 1, labelled with its cluster and owned
// by nothing, and LoadStore reads it back; a second CreateStore is a conflict.
func TestCreateAndLoad(t *testing.T) {
	c := storeClient(t)
	s := secretstest.Cluster(t, "prod", time.Now())
	if _, err := kube.CreateStore(t.Context(), c, cluster(""), s); err != nil {
		t.Fatal(err)
	}
	var sec corev1.Secret
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: "site", Name: "prod-secrets"}, &sec); err != nil {
		t.Fatal(err)
	}
	if sec.Type != kube.StoreType || sec.Labels[v1.LabelCluster] != "prod" || len(sec.OwnerReferences) != 0 || len(sec.Data[kube.StoreKey]) == 0 {
		t.Errorf("Secret = %+v, type %s", sec.ObjectMeta, sec.Type)
	}
	st, err := kube.LoadStore(t.Context(), c, cluster(""))
	if err != nil {
		t.Fatal(err)
	}
	if st.Secrets.StoreVersion != 1 || st.Secrets.Cluster != "prod" || st.Secrets.CA.Current.Certificate != s.CA.Current.Certificate || st.Name() != "prod-secrets" {
		t.Errorf("loaded store version %d of cluster %s, name %s", st.Secrets.StoreVersion, st.Secrets.Cluster, st.Name())
	}
	if _, err := kube.CreateStore(t.Context(), c, cluster(""), s); !errors.Is(err, kube.ErrStoreConflict) {
		t.Errorf("a second CreateStore = %v, want ErrStoreConflict", err)
	}
}

// CreateStore refuses another cluster's secrets and creates nothing.
func TestCreateRefusesAnotherClustersSecrets(t *testing.T) {
	c := storeClient(t)
	if _, err := kube.CreateStore(t.Context(), c, cluster(""), secretstest.Cluster(t, "edge", time.Now())); err == nil || !strings.Contains(err.Error(), "cluster edge's, not prod's") {
		t.Errorf("CreateStore = %v", err)
	}
	if _, err := kube.LoadStore(t.Context(), c, cluster("")); !errors.Is(err, kube.ErrStoreNotFound) {
		t.Errorf("LoadStore after a refused CreateStore = %v, want ErrStoreNotFound", err)
	}
}

func TestLoadMissing(t *testing.T) {
	if _, err := kube.LoadStore(t.Context(), storeClient(t), cluster("")); !errors.Is(err, kube.ErrStoreNotFound) {
		t.Errorf("LoadStore = %v, want ErrStoreNotFound", err)
	}
}

// LoadStore refuses a Secret without the key, one whose file chalkos does not read and one of
// another cluster's secrets, with ErrStoreInvalid and without quoting what the Secret holds.
func TestLoadInvalid(t *testing.T) {
	for want, data := range map[string]map[string][]byte{
		"holds no key secrets.json":  {"other": []byte("hunter2")},
		"parse the secrets file":     {kube.StoreKey: []byte("hunter2")},
		"cluster edge's, not prod's": {kube.StoreKey: encoded(t, "edge")},
	} {
		c := storeClient(t, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "kept", Namespace: "site"}, Data: data})
		_, err := kube.LoadStore(t.Context(), c, cluster("kept"))
		if !errors.Is(err, kube.ErrStoreInvalid) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("LoadStore = %v, want ErrStoreInvalid: %s", err, want)
		}
	}
}

// LoadStore refuses <cluster>-secrets without the store's type and the cluster's label: the
// store did not create it, so it neither reads nor writes over it.
func TestLoadRefusesAManagedSecretItDidNotCreate(t *testing.T) {
	data := encoded(t, "prod")
	for name, meta := range map[string]struct {
		typ    corev1.SecretType
		labels map[string]string
	}{
		"no label":        {kube.StoreType, nil},
		"another cluster": {kube.StoreType, map[string]string{v1.LabelCluster: "edge"}},
		"another type":    {corev1.SecretTypeOpaque, map[string]string{v1.LabelCluster: "prod"}},
	} {
		c := storeClient(t, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "prod-secrets", Namespace: "site", Labels: meta.labels},
			Type:       meta.typ,
			Data:       map[string][]byte{kube.StoreKey: data},
		})
		_, err := kube.LoadStore(t.Context(), c, cluster(""))
		if !errors.Is(err, kube.ErrStoreInvalid) || !strings.Contains(err.Error(), "not created for the Cluster prod") {
			t.Errorf("%s: LoadStore = %v, want ErrStoreInvalid", name, err)
		}
	}
}

// Save writes the store at the next store version, keeping the other keys of a referenced Secret,
// and a second writer that read the same version gets ErrStoreConflict and keeps what it read.
func TestSaveMovesTheVersionOn(t *testing.T) {
	c := storeClient(t, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kept", Namespace: "site"},
		Data:       map[string][]byte{kube.StoreKey: encoded(t, "prod"), "other": []byte("x")},
	})
	cl := cluster("kept")
	a, err := kube.LoadStore(t.Context(), c, cl)
	if err != nil {
		t.Fatal(err)
	}
	b, err := kube.LoadStore(t.Context(), c, cl)
	if err != nil {
		t.Fatal(err)
	}
	next, err := a.Secrets.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := next.Revoke("old", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := a.Save(t.Context(), c, next); err != nil {
		t.Fatal(err)
	}
	if a.Secrets.StoreVersion != 2 {
		t.Errorf("store version %d after a save, want 2", a.Secrets.StoreVersion)
	}
	if err := b.Save(t.Context(), c, next); !errors.Is(err, kube.ErrStoreConflict) {
		t.Errorf("a save over a newer store = %v, want ErrStoreConflict", err)
	}
	if b.Secrets.StoreVersion != 1 {
		t.Errorf("store version %d after a failed save, want 1", b.Secrets.StoreVersion)
	}
	if err := b.Unchanged(t.Context(), c, cl); !errors.Is(err, kube.ErrStoreConflict) || !strings.Contains(err.Error(), "moved on from store version 1 to 2") {
		t.Errorf("Unchanged = %v", err)
	}
	if err := a.Unchanged(t.Context(), c, cl); err != nil {
		t.Errorf("Unchanged after its own save = %v", err)
	}
	var sec corev1.Secret
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: "site", Name: "kept"}, &sec); err != nil {
		t.Fatal(err)
	}
	if string(sec.Data["other"]) != "x" {
		t.Errorf("the save dropped the key other: %v", sec.Data)
	}
	got, err := clustersecrets.ReadJSON(sec.Data[kube.StoreKey])
	if err != nil {
		t.Fatal(err)
	}
	if _, revoked := got.CutoffOf("old"); got.StoreVersion != 2 || !revoked {
		t.Errorf("saved store version %d, old revoked %v", got.StoreVersion, revoked)
	}
}

// ImportStore keeps the store version of the file it imports, and refuses a Secret that exists.
func TestImportStoreKeepsTheStoreVersion(t *testing.T) {
	s := secretstest.Cluster(t, "edge", time.Now())
	s.StoreVersion = 6
	cl := &v1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "edge", Namespace: "chalkos"},
		Spec: v1.ClusterSpec{Secrets: &v1.SecretsSource{SecretRef: &v1.LocalRef{Name: "edge-secrets"}}}}
	c := storeClient(t)
	st, err := kube.ImportStore(t.Context(), c, cl, s)
	if err != nil {
		t.Fatal(err)
	}
	if st.Secrets.StoreVersion != 6 || st.Name() != "edge-secrets" {
		t.Fatalf("store version %d, name %s", st.Secrets.StoreVersion, st.Name())
	}
	loaded, err := kube.LoadStore(t.Context(), c, cl)
	if err != nil || loaded.Secrets.StoreVersion != 6 {
		t.Fatalf("loaded %+v, %v", loaded, err)
	}
	var sec corev1.Secret
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: "chalkos", Name: "edge-secrets"}, &sec); err != nil {
		t.Fatal(err)
	}
	if sec.Type != kube.StoreType || sec.Labels[v1.LabelCluster] != "edge" {
		t.Errorf("type %s, labels %v", sec.Type, sec.Labels)
	}
	if _, err := kube.ImportStore(t.Context(), c, cl, s); !errors.Is(err, kube.ErrStoreConflict) {
		t.Fatalf("second import: %v, want ErrStoreConflict", err)
	}
}
