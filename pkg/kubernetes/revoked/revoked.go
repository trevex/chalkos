// Package revoked keeps the cluster's retired node names in a ConfigMap. A retired name is never
// issued again, so the admission policy that shuts out the nodes of those names refuses them for
// good, and the control planes' approver leaves their certificate requests pending. A time
// cutoff needs nothing here: a node reinstalled under its name keeps it.
package revoked

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

// The ConfigMap holds the list under Key as {"names": [...]}, in name order.
const (
	Namespace = metav1.NamespaceSystem
	Name      = "chalkos-revoked-nodes"
	Key       = "list"
)

// List is the retired names, in name order and each once.
type List []string

// Has reports whether name is retired.
func (l List) Has(name string) bool {
	_, ok := slices.BinarySearch(l, name)
	return ok
}

// With is the list with name added; l itself when it holds name already.
func (l List) With(name string) List {
	i, ok := slices.BinarySearch(l, name)
	if ok {
		return l
	}
	return slices.Insert(slices.Clone(l), i, name)
}

// stored is the ConfigMap's value under Key.
type stored struct {
	Names List `json:"names"`
}

// Load reads the list; a cluster without the ConfigMap has retired no name.
func Load(ctx context.Context, cs kubernetes.Interface) (List, error) {
	cm, err := cs.CoreV1().ConfigMaps(Namespace).Get(ctx, Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the retired names: %w", err)
	}
	return parse(cm)
}

// parse reads the list of the ConfigMap, sorted and each name once whatever wrote it.
func parse(cm *corev1.ConfigMap) (List, error) {
	data, ok := cm.Data[Key]
	if !ok {
		return nil, nil
	}
	var s stored
	if err := json.Unmarshal([]byte(data), &s); err != nil {
		return nil, fmt.Errorf("read the retired names: %s/%s: %w", Namespace, Name, err)
	}
	slices.Sort(s.Names)
	return slices.Compact(s.Names), nil
}

// Add retires name, unless room, when set, refuses the list with it, and reports whether the list
// changed; room's error is returned as it is. Another control plane may write the list in
// between: the write then conflicts, and Add starts over from what that one wrote.
func Add(ctx context.Context, cs kubernetes.Interface, name string, room func(List) error) (bool, error) {
	added := false
	retriable := func(err error) bool { return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) }
	err := retry.OnError(retry.DefaultRetry, retriable, func() error {
		added = false
		configMaps := cs.CoreV1().ConfigMaps(Namespace)
		cm, err := configMaps.Get(ctx, Name, metav1.GetOptions{})
		missing := apierrors.IsNotFound(err)
		if err != nil && !missing {
			return err
		}
		if missing {
			cm = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: Name}}
		}
		l, err := parse(cm)
		if err != nil {
			return err
		}
		if l.Has(name) {
			return nil
		}
		l = l.With(name)
		if room != nil {
			if err := room(l); err != nil {
				return err
			}
		}
		data, err := json.Marshal(stored{Names: l})
		if err != nil {
			return err
		}
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		cm.Data[Key] = string(data)
		if missing {
			_, err = configMaps.Create(ctx, cm, metav1.CreateOptions{})
		} else {
			_, err = configMaps.Update(ctx, cm, metav1.UpdateOptions{})
		}
		added = err == nil
		return err
	})
	if err != nil {
		return false, fmt.Errorf("retire %s: %w", name, err)
	}
	return added, nil
}
