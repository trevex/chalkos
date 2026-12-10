package kube

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
)

const (
	// StoreKey is the key of the Secret that holds the cluster's plaintext secrets file.
	StoreKey = "secrets.json"
	// StoreType is the type of the Secret the store creates for a cluster.
	StoreType corev1.SecretType = "fleet.chalkos.dev/secrets"
)

// Errors of the store. They name the Secret and what is wrong with it, never a value it holds.
var (
	// ErrStoreNotFound is LoadStore's error for a Secret that does not exist.
	ErrStoreNotFound = errors.New("the cluster's secrets store does not exist")
	// ErrStoreInvalid is LoadStore's error for a Secret without the key, whose secrets file chalkos
	// does not read or is another cluster's, or, for a managed store, that the store did not
	// create for the cluster.
	ErrStoreInvalid = errors.New("the Secret holds no secrets file of the cluster chalkos reads")
	// ErrStoreConflict is the error of a write over a Secret that changed since it was read, of a
	// CreateStore of a Secret that exists, and of Unchanged for a store that moved on.
	ErrStoreConflict = errors.New("the cluster's secrets store changed since it was read")
)

// Managed reports whether the store creates the cluster's Secret itself: the Cluster names none.
func Managed(c *v1.Cluster) bool { return c.Spec.Secrets == nil || c.Spec.Secrets.SecretRef == nil }

// StoreName is the name of the cluster's Secret: the one spec.secrets.secretRef names, else
// <cluster>-secrets.
func StoreName(c *v1.Cluster) string {
	if !Managed(c) {
		return c.Spec.Secrets.SecretRef.Name
	}
	return c.Name + "-secrets"
}

// Store is a cluster's secrets store as it was read: the secrets and the Secret that holds them,
// whose resourceVersion Save writes over.
type Store struct {
	Secrets clustersecrets.Secrets
	secret  *corev1.Secret
}

// Name is the name of the store's Secret.
func (st *Store) Name() string { return st.secret.Name }

// LoadStore reads the cluster's store through r, which reads past any cache, such as a manager's
// API reader. Other errors than ErrStoreNotFound and ErrStoreInvalid are the API server's.
func LoadStore(ctx context.Context, r client.Reader, c *v1.Cluster) (*Store, error) {
	key := client.ObjectKey{Namespace: c.Namespace, Name: StoreName(c)}
	var sec corev1.Secret
	switch err := r.Get(ctx, key, &sec); {
	case apierrors.IsNotFound(err):
		return nil, fmt.Errorf("Secret %s/%s: %w", key.Namespace, key.Name, ErrStoreNotFound)
	case err != nil:
		return nil, fmt.Errorf("read the secrets store %s/%s: %w", key.Namespace, key.Name, err)
	}
	// A managed store is the store's alone: a Secret of the name that someone else wrote is
	// neither read nor written over.
	if Managed(c) && (sec.Type != StoreType || sec.Labels[v1.LabelCluster] != c.Name) {
		return nil, fmt.Errorf("the Secret %s/%s is not of the type %s with the label %s=%s: it was not created for the Cluster %s: %w",
			key.Namespace, key.Name, StoreType, v1.LabelCluster, c.Name, c.Name, ErrStoreInvalid)
	}
	data, ok := sec.Data[StoreKey]
	if !ok {
		return nil, fmt.Errorf("the Secret %s/%s holds no key %s: %w", key.Namespace, key.Name, StoreKey, ErrStoreInvalid)
	}
	s, err := clustersecrets.ReadJSON(data)
	if err == nil {
		err = s.CheckCluster(c.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("the Secret %s/%s: %w: %w", key.Namespace, key.Name, ErrStoreInvalid, err)
	}
	return &Store{Secrets: s, secret: &sec}, nil
}

// CreateStore creates the cluster's managed store with s, the cluster's secrets, at store version
// 1, the file's first write. Nothing owns the Secret: deleting the Cluster keeps the CA its
// installed nodes trust. A Secret of the name that exists already is ErrStoreConflict.
func CreateStore(ctx context.Context, c client.Client, cl *v1.Cluster, s clustersecrets.Secrets) (*Store, error) {
	if err := s.CheckCluster(cl.Name); err != nil {
		return nil, err
	}
	s.StoreVersion = 1
	return createStore(ctx, c, cl, s)
}

// ImportStore creates the Secret the Cluster names, else <cluster>-secrets, with s, a secrets file
// chalkctl cluster import reads, keeping its store version, of type StoreType with the cluster
// label. A Secret of the name that exists already is ErrStoreConflict.
func ImportStore(ctx context.Context, c client.Client, cl *v1.Cluster, s clustersecrets.Secrets) (*Store, error) {
	if err := s.CheckCluster(cl.Name); err != nil {
		return nil, err
	}
	return createStore(ctx, c, cl, s)
}

// ImportSecret is the Secret ImportStore creates, for chalkctl cluster import --out to write.
func ImportSecret(cl *v1.Cluster, s clustersecrets.Secrets) (*corev1.Secret, error) {
	if err := s.CheckCluster(cl.Name); err != nil {
		return nil, err
	}
	return storeSecret(cl, s)
}

// storeSecret is the store's Secret with s as it is.
func storeSecret(cl *v1.Cluster, s clustersecrets.Secrets) (*corev1.Secret, error) {
	data, err := s.Encode()
	if err != nil {
		return nil, err
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: StoreName(cl), Namespace: cl.Namespace, Labels: map[string]string{v1.LabelCluster: cl.Name}},
		Type:       StoreType,
		Data:       map[string][]byte{StoreKey: data},
	}, nil
}

// createStore creates the store's Secret with s as it is.
func createStore(ctx context.Context, c client.Client, cl *v1.Cluster, s clustersecrets.Secrets) (*Store, error) {
	sec, err := storeSecret(cl, s)
	if err != nil {
		return nil, err
	}
	switch err := c.Create(ctx, sec); {
	case apierrors.IsAlreadyExists(err):
		return nil, fmt.Errorf("create the secrets store %s/%s: %w", sec.Namespace, sec.Name, ErrStoreConflict)
	case err != nil:
		return nil, fmt.Errorf("create the secrets store %s/%s: %w", sec.Namespace, sec.Name, err)
	}
	return &Store{Secrets: s, secret: sec}, nil
}

// Save writes next in place of the store's secrets at the next store version, unless the Secret
// changed since it was read: then the error wraps ErrStoreConflict and st stays as it was. The
// Secret's other keys stay as they are.
func (st *Store) Save(ctx context.Context, c client.Client, next clustersecrets.Secrets) error {
	next.StoreVersion = st.Secrets.StoreVersion + 1
	data, err := next.Encode()
	if err != nil {
		return err
	}
	sec := st.secret.DeepCopy()
	sec.Data[StoreKey] = data
	switch err := c.Update(ctx, sec); {
	case apierrors.IsConflict(err):
		return fmt.Errorf("save the secrets store %s/%s: %w", sec.Namespace, sec.Name, ErrStoreConflict)
	case err != nil:
		return fmt.Errorf("save the secrets store %s/%s: %w", sec.Namespace, sec.Name, err)
	}
	st.Secrets, st.secret = next, sec
	return nil
}

// Unchanged reads the cluster's store again through r and refuses with ErrStoreConflict when its
// store version moved on since st was read, as a sync or a rotation moves it: material cut from st
// would be from before.
func (st *Store) Unchanged(ctx context.Context, r client.Reader, c *v1.Cluster) error {
	now, err := LoadStore(ctx, r, c)
	if err != nil {
		return err
	}
	if now.Secrets.StoreVersion != st.Secrets.StoreVersion {
		return fmt.Errorf("the secrets store %s moved on from store version %d to %d: %w", st.Name(), st.Secrets.StoreVersion, now.Secrets.StoreVersion, ErrStoreConflict)
	}
	return nil
}
