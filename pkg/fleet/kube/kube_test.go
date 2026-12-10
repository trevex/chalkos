package kube

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
)

func ref(name string) []v1.ConfigRef { return []v1.ConfigRef{{Name: name}} }

func meta(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: "fleet"} }

// owned is a Machine that the pool created from an entry of its machines.
func owned(name, pool string) v1.Machine {
	yes := true
	m := v1.Machine{ObjectMeta: meta(name), Spec: v1.MachineSpec{ClusterRef: v1.LocalRef{Name: "c"}, PoolRef: v1.LocalRef{Name: pool}}}
	m.OwnerReferences = []metav1.OwnerReference{{APIVersion: v1.GroupVersion.String(), Kind: "MachinePool", Name: pool, UID: "u", Controller: &yes}}
	return m
}

// configDoc is a config document of its JSON.
func configDoc(text string) v1.ConfigDocument {
	var d v1.ConfigDocument
	if err := d.UnmarshalJSON([]byte(text)); err != nil {
		panic(err)
	}
	return d
}

// secret is a MachineConfig of one Secret of the name.
func secret(name string) v1.MachineConfig {
	return v1.MachineConfig{ObjectMeta: meta(name), Spec: v1.MachineConfigSpec{Documents: []v1.ConfigDocument{
		configDoc(`{"apiVersion": "chalkos.dev/v1alpha1", "kind": "Secret", "metadata": {"name": "` + name + `"}, "spec": {"data": {"k": "v"}}}`),
	}}}
}

// objects are the cluster c with the pool p: n1 inline, which p owns a Machine of,
// and n2 a Machine of its own.
func objects() Objects {
	stop := true
	n2 := v1.Machine{ObjectMeta: meta("n2"), Spec: v1.MachineSpec{
		ClusterRef:      v1.LocalRef{Name: "c"},
		PoolRef:         v1.LocalRef{Name: "p"},
		MachineSettings: v1.MachineSettings{Address: "10.0.0.2", Configs: ref("e"), Facts: &apiextensionsv1.JSON{Raw: []byte(`{"disk": "/dev/vda", "slots": 2}`)}, Locked: true},
	}}
	return Objects{
		Cluster: v1.Cluster{ObjectMeta: meta("c"), Spec: v1.ClusterSpec{
			Images:           map[string]v1.Image{"img": {Source: v1.ImageSource{OCI: "registry.example/img:v1"}}},
			Configs:          append(ref("a"), ref("b")...),
			Secrets:          &v1.SecretsSource{SecretRef: &v1.LocalRef{Name: "c-secrets"}},
			BootstrapClients: []v1.BootstrapClient{{SecretRef: &v1.LocalRef{Name: "c-installer"}}},
			Rollout:          &v1.Rollout{MaxUnavailable: 1, StopOnFailure: &stop}, Paused: true,
		}},
		MachinePools: []v1.MachinePool{{ObjectMeta: meta("p"), Spec: v1.MachinePoolSpec{
			ClusterRef: v1.LocalRef{Name: "c"}, ImageName: "img", Configs: ref("c"),
			Machines: map[string]v1.MachineSettings{"n1": {Address: "10.0.0.1", Configs: ref("d")}},
		}}},
		Machines:       []v1.Machine{owned("n1", "p"), n2},
		MachineConfigs: []v1.MachineConfig{secret("a"), secret("b"), secret("c"), secret("d"), secret("e")},
	}
}

// parse parses YAML documents.
func parse(t *testing.T, text string) []config.Document {
	t.Helper()
	docs, err := config.Parse(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

// TestDocuments converts the objects to the cluster documents chalkctl reads: no paused, no Machine
// that a pool owns, and the MachineConfigs the cluster names.
func TestDocuments(t *testing.T) {
	got, err := objects().Documents()
	if err != nil {
		t.Fatal(err)
	}
	want := parse(t, `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: c}
spec:
  images: {img: {source: {oci: "registry.example/img:v1"}}}
  configs: [{name: a}, {name: b}]
  secrets: {secretRef: {name: c-secrets}}
  bootstrapClients: [{secretRef: {name: c-installer}}]
  rollout: {maxUnavailable: 1, stopOnFailure: true}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: p}
spec:
  clusterRef: {name: c}
  imageName: img
  configs: [{name: c}]
  machines: {n1: {address: 10.0.0.1, configs: [{name: d}]}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Machine
metadata: {name: n2}
spec:
  clusterRef: {name: c}
  poolRef: {name: p}
  address: 10.0.0.2
  configs: [{name: e}]
  facts: {disk: /dev/vda, slots: 2}
  locked: true
`)
	var from []string
	for i, l := range got {
		from = append(from, l.From)
		if i < len(want) && !reflect.DeepEqual(l.Doc.Object, want[i].Object) {
			t.Errorf("%s:\ngot  %v\nwant %v", l.From, l.Doc.Object, want[i].Object)
		}
	}
	if w := []string{"Cluster/c", "MachinePool/p", "Machine/n2", "MachineConfig/a", "MachineConfig/b", "MachineConfig/c", "MachineConfig/d", "MachineConfig/e"}; !slices.Equal(from, w) {
		t.Errorf("documents from %v, want %v", from, w)
	}
}

// TestDocumentsWithANodeTemplate keeps a pool's nodeTemplate as written.
func TestDocumentsWithANodeTemplate(t *testing.T) {
	o := objects()
	o.MachinePools[0].Spec.NodeTemplate = []v1.ConfigDocument{configDoc(`{"apiVersion": "chalkos.dev/v1alpha1", "kind": "Secret", "metadata": {"name": "${machine.metadata.name}"}, "spec": {"data": {}}}`)}
	docs, err := o.Documents()
	if err != nil {
		t.Fatal(err)
	}
	spec := docs[1].Doc.Object["spec"].(map[string]any)
	want := parse(t, `{apiVersion: chalkos.dev/v1alpha1, kind: Secret, metadata: {name: "${machine.metadata.name}"}, spec: {data: {}}}`)[0].Object
	if got := spec["nodeTemplate"]; !reflect.DeepEqual(got, []any{want}) {
		t.Errorf("nodeTemplate = %v, want [%v]", got, want)
	}
}

// TestBuild builds the cluster: each node gets the documents of its cluster's, its pool's and its
// own MachineConfigs.
func TestBuild(t *testing.T) {
	c, err := objects().Build(t.Context(), fleet.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Name() != "c" {
		t.Errorf("Name = %s", c.Name())
	}
	if got := c.NodeNames(); !slices.Equal(got, []string{"n1", "n2"}) {
		t.Errorf("NodeNames = %v", got)
	}
	for node, want := range map[string][]string{"n1": {"a", "b", "c", "d"}, "n2": {"a", "b", "c", "e"}} {
		nc, err := c.Node(node)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range nc.Documents {
			got = append(got, d.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("documents of %s = %v, want %v", node, got, want)
		}
	}
	if got := c.Pool("n2").Spec.Machines["n2"].Facts["slots"]; got != int64(2) {
		t.Errorf("facts.slots of n2 = %#v, want int64 2", got)
	}
}

// A pool's Machine being deleted, which the pool no longer lists, stays a node of its cluster
// until its finalizer goes; one the pool still lists comes from the pool's entry as before.
func TestAMachineBeingRemovedStaysANode(t *testing.T) {
	o := objects()
	now := metav1.Now()
	gone := owned("n3", "p")
	gone.DeletionTimestamp, gone.Finalizers = &now, []string{"fleet.chalkos.dev/remove"}
	gone.Spec.Address = "10.0.0.3"
	o.Machines = append(o.Machines, gone)
	c, err := o.Build(t.Context(), fleet.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.NodeNames(); !slices.Equal(got, []string{"n1", "n2", "n3"}) {
		t.Fatalf("NodeNames = %v, want n3 too", got)
	}
	// n1, which the pool lists, being deleted too, is declared once, by the pool.
	o.Machines[0].DeletionTimestamp = &now
	if _, err := o.Build(t.Context(), fleet.Options{}); err != nil {
		t.Fatalf("a listed Machine being deleted: %v", err)
	}
}

// A Machine being deleted whose pool is gone too is left out, so the rest of the cluster still
// builds; without its pool there is no node to remove it from.
func TestAMachineOfAGonePoolIsLeftOut(t *testing.T) {
	o := objects()
	now := metav1.Now()
	gone := owned("n9", "q")
	gone.DeletionTimestamp, gone.Finalizers = &now, []string{"fleet.chalkos.dev/remove"}
	o.Machines = append(o.Machines, gone)
	c, err := o.Build(t.Context(), fleet.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.NodeNames(); !slices.Equal(got, []string{"n1", "n2"}) {
		t.Fatalf("NodeNames = %v, want n9 left out", got)
	}
}

// TestBuildTakesOptions passes the options to fleet.Read.
func TestBuildTakesOptions(t *testing.T) {
	var seen int
	opts := fleet.Options{
		Filters: []fleet.Filter{func(docs []config.Document) []config.Document {
			seen++
			return docs[:1]
		}},
	}
	c, err := objects().Build(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	nc, err := c.Node("n1")
	if err != nil {
		t.Fatal(err)
	}
	if seen != 1 || len(nc.Documents) != 1 || nc.Documents[0].Name != "a" {
		t.Errorf("filter ran %d times; documents of n1 = %v", seen, nc.Documents)
	}
}

// TestErrors gives the errors of objects that make no cluster.
func TestErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*Objects)
		node   string
		want   string
	}{
		"an unknown image": {
			change: func(o *Objects) { o.MachinePools[0].Spec.ImageName = "nope" },
			want:   "MachinePool/p: MachinePool p: imageName names nope, which the images of Cluster c do not define",
		},
		"a machine twice": {
			change: func(o *Objects) { o.Machines[0].OwnerReferences = nil },
			want:   "Machine/n1: Machine n1: n1 is declared twice: here and in MachinePool/p",
		},
		"a missing MachineConfig": {
			change: func(o *Objects) { o.MachineConfigs = o.MachineConfigs[:4] },
			want:   "Machine/n2: Machine n2: configs[0] names the MachineConfig e, which does not exist",
		},
		"a MachineConfig of a cluster document": {
			change: func(o *Objects) {
				o.MachineConfigs[4].Spec.Documents = []v1.ConfigDocument{configDoc(`{"apiVersion": "fleet.chalkos.dev/v1alpha1", "kind": "MachinePool", "metadata": {"name": "p"}}`)}
			},
			want: "MachineConfig/e: MachineConfig e: documents[0] is a MachinePool, a cluster document; declare it at the top level",
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := objects()
			tc.change(&o)
			c, err := o.Build(t.Context(), fleet.Options{})
			if tc.node != "" && err == nil {
				_, err = c.Node(tc.node)
			}
			if err == nil || err.Error() != tc.want {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// A MachineConfig the cluster does not name is no document of it: another cluster's, even one
// that would not build, does not stop it.
func TestDocumentsLeaveOutOtherMachineConfigs(t *testing.T) {
	o := objects()
	other := secret("other")
	other.Spec.Documents = []v1.ConfigDocument{configDoc(`{"apiVersion": "fleet.chalkos.dev/v1alpha1", "kind": "Cluster", "metadata": {"name": "x"}}`)}
	o.MachineConfigs = append(o.MachineConfigs, other)
	if _, err := o.Build(t.Context(), fleet.Options{}); err != nil {
		t.Fatal(err)
	}
}

// fakeClient is a client of the objects.
func fakeClient(t *testing.T, objs ...client.Object) client.WithWatch {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

// clientObjects are the objects as a client holds them.
func clientObjects(o Objects) []client.Object {
	objs := []client.Object{&o.Cluster}
	for i := range o.MachinePools {
		objs = append(objs, &o.MachinePools[i])
	}
	for i := range o.Machines {
		objs = append(objs, &o.Machines[i])
	}
	for i := range o.MachineConfigs {
		objs = append(objs, &o.MachineConfigs[i])
	}
	return objs
}

// TestBuildFromAClient reads the objects of one Cluster through a client: the Cluster of the name
// in the namespace, not one of another namespace.
func TestBuildFromAClient(t *testing.T) {
	other := v1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "c", Namespace: "other"}}
	c := fakeClient(t, append(clientObjects(objects()), &other)...)
	cl, err := Build(t.Context(), c, "fleet", "c", fleet.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := cl.NodeNames(); !slices.Equal(got, []string{"n1", "n2"}) {
		t.Errorf("NodeNames = %v", got)
	}
	if _, err := cl.Node("n2"); err != nil {
		t.Errorf("Node(n2) = %v", err)
	}
	if _, err := Build(t.Context(), c, "empty", "c", fleet.Options{}); !apierrors.IsNotFound(err) {
		t.Errorf("Build(empty) = %v", err)
	}
}

// Build builds one Cluster from the objects of the namespace that name it: another Cluster that
// does not build, here for an image its pool names but it lacks, does not stop it, and Machines
// of the other Cluster stay out.
func TestBuildBuildsOneCluster(t *testing.T) {
	ctx := t.Context()
	c := fakeClient(t,
		&v1.Cluster{ObjectMeta: meta("db"), Spec: v1.ClusterSpec{Images: map[string]v1.Image{"y": {Source: v1.ImageSource{OCI: "ghcr.io/e/y:v1"}}}}},
		&v1.Cluster{ObjectMeta: meta("broken")},
		&v1.MachinePool{ObjectMeta: meta("db"), Spec: v1.MachinePoolSpec{ClusterRef: v1.LocalRef{Name: "db"}, ImageName: "y"}},
		&v1.MachinePool{ObjectMeta: meta("b"), Spec: v1.MachinePoolSpec{ClusterRef: v1.LocalRef{Name: "broken"}, ImageName: "nope"}},
		&v1.Machine{ObjectMeta: meta("db1"), Spec: v1.MachineSpec{ClusterRef: v1.LocalRef{Name: "db"}, PoolRef: v1.LocalRef{Name: "db"}}},
		&v1.Machine{ObjectMeta: meta("b1"), Spec: v1.MachineSpec{ClusterRef: v1.LocalRef{Name: "broken"}, PoolRef: v1.LocalRef{Name: "b"}}},
	)
	db, err := Build(ctx, c, "fleet", "db", fleet.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := db.NodeNames(); !slices.Equal(got, []string{"db1"}) {
		t.Errorf("db's nodes = %v", got)
	}
	if _, err := Build(ctx, c, "fleet", "broken", fleet.Options{}); err == nil || !strings.Contains(err.Error(), "imageName names nope") {
		t.Errorf("broken: %v", err)
	}
	if _, err := Build(ctx, c, "fleet", "gone", fleet.Options{}); !apierrors.IsNotFound(err) {
		t.Errorf("a Cluster that does not exist: %v", err)
	}
}

// TestListNamesTheKind names the kind it could not list, such as one whose CRD is missing or
// that RBAC does not let it read, and keeps the error.
func TestListNamesTheKind(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	denied := errors.New("forbidden")
	cluster := objects().Cluster
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&cluster).WithInterceptorFuncs(interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, l client.ObjectList, opts ...client.ListOption) error {
			if _, ok := l.(*v1.MachinePoolList); ok {
				return denied
			}
			return c.List(ctx, l, opts...)
		},
	}).Build()
	_, err := List(t.Context(), c, "fleet", "c")
	if !errors.Is(err, denied) || err.Error() != "list MachinePools of namespace fleet: forbidden" {
		t.Errorf("List = %v", err)
	}
}

// TestFingerprintIsTheControllers leaves a machine's fingerprint out of the documents chalkctl
// reads, of an inline machine and of a Machine of its own, so the cluster builds.
func TestFingerprintIsTheControllers(t *testing.T) {
	o := objects()
	o.MachinePools[0].Spec.Machines["n1"] = v1.MachineSettings{Address: "10.0.0.1", Configs: ref("d"), Fingerprint: "sha256:ab"}
	o.Machines[1].Spec.Fingerprint = "cd"
	docs, err := o.Documents()
	if err != nil {
		t.Fatal(err)
	}
	pool := docs[1].Doc.Object["spec"].(map[string]any)["machines"].(map[string]any)["n1"].(map[string]any)
	if _, ok := pool["fingerprint"]; ok {
		t.Errorf("pool entry n1 = %v, want no fingerprint", pool)
	}
	if _, ok := docs[2].Doc.Object["spec"].(map[string]any)["fingerprint"]; ok {
		t.Errorf("Machine n2 = %v, want no fingerprint", docs[2].Doc.Object)
	}
	if _, err := o.Build(t.Context(), fleet.Options{}); err != nil {
		t.Fatal(err)
	}
}

// endpoint is an Endpoint object of the cluster c with the document name api.
func endpoint(name, cluster, address string) v1.Endpoint {
	return v1.Endpoint{ObjectMeta: meta(name), Spec: v1.EndpointSpec{
		ClusterRef: v1.LocalRef{Name: cluster}, Name: "api",
		Addresses: []string{address}, Ports: []v1.EndpointPort{{Name: "apiserver", Port: 6443}},
	}}
}

// An Endpoint object is a document of every node of its cluster, ahead of the cluster's configs.
func TestEndpointObjectsAreDocuments(t *testing.T) {
	o := objects()
	o.Endpoints = []v1.Endpoint{endpoint("c-api", "c", "172.18.255.10")}
	c, err := o.Build(t.Context(), fleet.Options{})
	if err != nil {
		t.Fatal(err)
	}
	nc, err := c.Node("n1")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range nc.Documents {
		got = append(got, d.Kind+"/"+d.Name)
	}
	if want := []string{"Endpoint/api", "Secret/a", "Secret/b", "Secret/c", "Secret/d"}; !slices.Equal(got, want) {
		t.Fatalf("documents of n1 = %v, want %v", got, want)
	}
	ep, err := config.Documents(nc.Documents).Endpoint("api")
	if err != nil {
		t.Fatal(err)
	}
	if ep.Addresses[0].String() != "172.18.255.10" || ep.Ports[0] != (config.Port{Name: "apiserver", Port: 6443}) {
		t.Errorf("Endpoint api = %+v", ep)
	}
}

// An Endpoint document of the same name in the cluster's files is refused, naming both sources.
func TestEndpointObjectAndDocumentOfOneName(t *testing.T) {
	o := objects()
	o.Endpoints = []v1.Endpoint{endpoint("c-api", "c", "172.18.255.10")}
	o.MachineConfigs[0].Spec.Documents = append(o.MachineConfigs[0].Spec.Documents,
		configDoc(`{"apiVersion": "chalkos.dev/v1alpha1", "kind": "Endpoint", "metadata": {"name": "api"}, "spec": {"addresses": ["10.0.0.10"]}}`))
	c, err := o.Build(t.Context(), fleet.Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Node("n1")
	if want := `node n1: the cluster's Endpoint objects and MachineConfig/a both hold Endpoint "api"`; err == nil || err.Error() != want {
		t.Fatalf("Node = %v, want %s", err, want)
	}
}

// List takes the Endpoints whose clusterRef names the cluster, and no other.
func TestListTakesTheClustersEndpoints(t *testing.T) {
	o := objects()
	mine, theirs := endpoint("c-api", "c", "172.18.255.10"), endpoint("d-api", "d", "172.18.255.11")
	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&o.Cluster, &mine, &theirs).Build()
	got, err := List(t.Context(), cl, "fleet", "c")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Endpoints) != 1 || got.Endpoints[0].Name != "c-api" {
		t.Fatalf("Endpoints = %+v", got.Endpoints)
	}
}
