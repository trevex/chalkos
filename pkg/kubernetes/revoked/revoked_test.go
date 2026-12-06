package revoked

import (
	"context"
	"errors"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func load(t *testing.T, cs *fake.Clientset) List {
	t.Helper()
	l, err := Load(context.Background(), cs)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestLoadWithoutConfigMap(t *testing.T) {
	if l := load(t, fake.NewClientset()); len(l) != 0 {
		t.Errorf("list %v, want it empty", l)
	}
}

// TestAdd retires names once each and keeps them in name order, as {"names": [...]}.
func TestAdd(t *testing.T) {
	ctx := context.Background()
	cs := fake.NewClientset()
	for _, tc := range []struct {
		name  string
		added bool
	}{{"w2", true}, {"w1", true}, {"w2", false}} {
		if added, err := Add(ctx, cs, tc.name, nil); err != nil || added != tc.added {
			t.Errorf("Add(%s) = %v, %v; want %v", tc.name, added, err, tc.added)
		}
	}
	if l := load(t, cs); !slices.Equal(l, List{"w1", "w2"}) || !l.Has("w1") || l.Has("w3") {
		t.Errorf("list %v, want w1 and w2", l)
	}
	cm, err := cs.CoreV1().ConfigMaps(Namespace).Get(ctx, Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := cm.Data[Key]; got != `{"names":["w1","w2"]}` {
		t.Errorf("stored as %q", got)
	}
}

// TestAddChecksRoom asks room about the list with the name, and adds nothing it refuses; a name
// listed already needs no room.
func TestAddChecksRoom(t *testing.T) {
	ctx := context.Background()
	cs := fake.NewClientset()
	if _, err := Add(ctx, cs, "w1", nil); err != nil {
		t.Fatal(err)
	}
	full := errors.New("full")
	var asked List
	if _, err := Add(ctx, cs, "w2", func(l List) error { asked = l; return full }); !errors.Is(err, full) {
		t.Errorf("Add past the room: %v", err)
	}
	if !slices.Equal(asked, List{"w1", "w2"}) || !slices.Equal(load(t, cs), List{"w1"}) {
		t.Errorf("asked about %v, list %v", asked, load(t, cs))
	}
	if added, err := Add(ctx, cs, "w1", func(List) error { return full }); err != nil || added {
		t.Errorf("Add of a listed name: %v, %v", added, err)
	}
}

// TestLoadSortsAndDedups reads a list written by hand in name order, each name once, and refuses
// one it cannot parse.
func TestLoadSortsAndDedups(t *testing.T) {
	cs := fake.NewClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: Name},
		Data:       map[string]string{Key: `{"names":["w2","w1","w2"]}`},
	})
	if l := load(t, cs); !slices.Equal(l, List{"w1", "w2"}) {
		t.Errorf("list %v", l)
	}
	broken := fake.NewClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: Name},
		Data:       map[string]string{Key: `{"names":`},
	})
	if _, err := Load(context.Background(), broken); err == nil {
		t.Error("a broken list loads")
	}
}

func TestAddRetriesConflicts(t *testing.T) {
	ctx := context.Background()
	cs := fake.NewClientset()
	if _, err := Add(ctx, cs, "w1", nil); err != nil {
		t.Fatal(err)
	}
	conflicts := 0
	gvr := corev1.SchemeGroupVersion.WithResource("configmaps")
	cs.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		if conflicts > 0 {
			return false, nil, nil
		}
		conflicts++
		// Another control plane retires w3 between this one's read and its update.
		cm, err := cs.Tracker().Get(gvr, Namespace, Name)
		if err != nil {
			return true, nil, err
		}
		other := cm.(*corev1.ConfigMap).DeepCopy()
		other.Data[Key] = `{"names":["w1","w3"]}`
		if err := cs.Tracker().Update(gvr, other, Namespace); err != nil {
			return true, nil, err
		}
		return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, Name, nil)
	})
	if _, err := Add(ctx, cs, "w2", nil); err != nil {
		t.Fatal(err)
	}
	if conflicts != 1 {
		t.Errorf("%d conflicts, want 1", conflicts)
	}
	if l := load(t, cs); !slices.Equal(l, List{"w1", "w2", "w3"}) {
		t.Errorf("list %v, want w1, w2 and w3", l)
	}
}

// TestAddRetriesACreateRace adds again when another control plane created the list first.
func TestAddRetriesACreateRace(t *testing.T) {
	ctx := context.Background()
	cs := fake.NewClientset()
	raced := false
	cs.PrependReactor("create", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		if raced {
			return false, nil, nil
		}
		raced = true
		other := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: Name},
			Data:       map[string]string{Key: `{"names":["w3"]}`},
		}
		if err := cs.Tracker().Add(other); err != nil {
			return true, nil, err
		}
		return true, nil, apierrors.NewAlreadyExists(schema.GroupResource{Resource: "configmaps"}, Name)
	})
	if _, err := Add(ctx, cs, "w1", nil); err != nil {
		t.Fatal(err)
	}
	if l := load(t, cs); !slices.Equal(l, List{"w1", "w3"}) {
		t.Errorf("list %v, want w1 and w3", l)
	}
}
