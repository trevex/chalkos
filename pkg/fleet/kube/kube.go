// Package kube builds one chalkos cluster of a Kubernetes namespace from its fleet.chalkos.dev
// objects: the Cluster, the MachinePools and Machines that name it and the MachineConfigs they
// name become the cluster documents chalkctl reads. Its Endpoint objects are Endpoint documents
// every node of the cluster gets first. A namespace holds any number of Clusters, each built on
// its own. It reads the objects through a controller-runtime client.Reader, such as a
// controller's cached client.
//
// FromCluster goes the other way: it turns a cluster of cluster files into the objects that hold
// it, as chalkctl cluster import creates them. Location names the namespace of a Kubernetes
// cluster they go to.
package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
)

// Objects are the objects of one Cluster.
type Objects struct {
	Cluster        v1.Cluster
	MachinePools   []v1.MachinePool
	Machines       []v1.Machine
	MachineConfigs []v1.MachineConfig
	// Endpoints are the Endpoint objects whose clusterRef names the cluster.
	Endpoints []v1.Endpoint
}

// List reads the Cluster of the name in namespace and the objects that name it: the MachinePools
// and Machines and the Endpoints whose spec.clusterRef names it, and every MachineConfig of the
// namespace, which the Cluster's configs may name. A Cluster that does not exist is the API
// server's NotFound.
func List(ctx context.Context, c client.Reader, namespace, cluster string) (Objects, error) {
	var o Objects
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: cluster}, &o.Cluster); err != nil {
		return Objects{}, err
	}
	var (
		pools     v1.MachinePoolList
		machines  v1.MachineList
		configs   v1.MachineConfigList
		endpoints v1.EndpointList
	)
	for _, l := range []struct {
		kind string
		list client.ObjectList
	}{
		{fleet.KindMachinePool, &pools}, {fleet.KindMachine, &machines}, {"MachineConfig", &configs},
		{"Endpoint", &endpoints},
	} {
		// The error names the kind, as for a CRD that is missing or a kind RBAC does not let c list.
		if err := c.List(ctx, l.list, client.InNamespace(namespace)); err != nil {
			return Objects{}, fmt.Errorf("list %ss of namespace %s: %w", l.kind, namespace, err)
		}
	}
	for _, p := range pools.Items {
		if p.Spec.ClusterRef.Name == cluster {
			o.MachinePools = append(o.MachinePools, p)
		}
	}
	for _, m := range machines.Items {
		if m.Spec.ClusterRef.Name == cluster {
			o.Machines = append(o.Machines, m)
		}
	}
	for _, e := range endpoints.Items {
		if e.Spec.ClusterRef.Name == cluster {
			o.Endpoints = append(o.Endpoints, e)
		}
	}
	o.MachineConfigs = configs.Items
	return o, nil
}

// Build lists the Cluster of the name in namespace and builds it, as Objects.Build does.
func Build(ctx context.Context, c client.Reader, namespace, cluster string, opts fleet.Options) (*fleet.Cluster, error) {
	o, err := List(ctx, c, namespace, cluster)
	if err != nil {
		return nil, err
	}
	return o.Build(ctx, opts)
}

// Build builds the Cluster of the objects with fleet.Read: its Endpoint objects become
// opts.Endpoints.
func (o Objects) Build(ctx context.Context, opts fleet.Options) (*fleet.Cluster, error) {
	located, err := o.Documents()
	if err != nil {
		return nil, err
	}
	if opts.Endpoints, err = o.EndpointDocuments(); err != nil {
		return nil, err
	}
	docs, err := fleet.Read(ctx, located, opts)
	if err != nil {
		return nil, err
	}
	return docs.Cluster(o.Cluster.Name)
}

// Documents are the cluster documents of the objects, each held by "Kind/name": the Cluster, the
// MachinePools, the Machines that no MachinePool owns and the MachineConfigs they name. A pool's
// inline machines declare the Machines it owns already. A Machine a pool owns that is being
// deleted and that the pool no longer lists is a document of its own until it goes. The fields
// only the controller reads are left out.
func (o Objects) Documents() ([]fleet.Located, error) {
	var docs []fleet.Located
	add := func(kind, name string, spec any) error {
		d, err := document(kind, name, spec)
		if err != nil {
			return fmt.Errorf("%s/%s: %w", kind, name, err)
		}
		docs = append(docs, fleet.Located{From: kind + "/" + name, Doc: d})
		return nil
	}
	if err := add(fleet.KindCluster, o.Cluster.Name, o.Cluster.Spec); err != nil {
		return nil, err
	}
	named := slices.Clone(o.Cluster.Spec.Configs)
	for _, p := range o.MachinePools {
		if err := add(fleet.KindMachinePool, p.Name, p.Spec); err != nil {
			return nil, err
		}
		named = append(named, p.Spec.Configs...)
		for _, n := range slices.Sorted(maps.Keys(p.Spec.Machines)) {
			named = append(named, p.Spec.Machines[n].Configs...)
		}
	}
	for _, m := range o.Machines {
		if OwnedByPool(&m) && !o.removing(&m) {
			continue
		}
		if err := add(fleet.KindMachine, m.Name, m.Spec); err != nil {
			return nil, err
		}
		named = append(named, m.Spec.Configs...)
	}
	// Only the MachineConfigs the cluster names: another cluster's are no concern of this one.
	for _, mc := range o.MachineConfigs {
		if slices.ContainsFunc(named, func(r v1.ConfigRef) bool { return r.Name == mc.Name }) {
			if err := add(fleet.KindMachineConfig, mc.Name, mc.Spec); err != nil {
				return nil, err
			}
		}
	}
	return docs, nil
}

// EndpointDocuments are the Endpoint documents of the cluster's Endpoint objects, which every
// node of the cluster gets first.
func (o Objects) EndpointDocuments() ([]config.Document, error) {
	var docs []config.Document
	for _, e := range o.Endpoints {
		spec := map[string]any{"addresses": e.Spec.Addresses}
		if e.Spec.Host != "" {
			spec["host"] = e.Spec.Host
		}
		if len(e.Spec.Ports) > 0 {
			spec["ports"] = e.Spec.Ports
		}
		raw, err := json.Marshal(map[string]any{
			"apiVersion": config.CoreAPI, "kind": "Endpoint",
			"metadata": map[string]any{"name": e.Spec.Name}, "spec": spec,
		})
		if err != nil {
			return nil, err
		}
		parsed, err := config.Parse(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("Endpoint %s: %w", e.Name, err)
		}
		docs = append(docs, parsed...)
	}
	return docs, nil
}

// removing reports whether the Machine a pool owns is being deleted and its pool no longer lists
// it: its node stays in the cluster, as a Machine of its own, until the controller's finalizer
// removed it, so the remove phase sees it as a node of the cluster. One whose pool is gone too is
// left out, since its poolRef would name no pool and fail the whole cluster's build.
func (o Objects) removing(m *v1.Machine) bool {
	if m.DeletionTimestamp == nil {
		return false
	}
	for _, p := range o.MachinePools {
		if p.Name == m.Spec.PoolRef.Name {
			_, listed := p.Spec.Machines[m.Name]
			return !listed
		}
	}
	return false
}

// OwnedByPool tells whether a MachinePool owns the Machine: the pool created it from an entry of
// its machines.
func OwnedByPool(m *v1.Machine) bool {
	for _, r := range m.OwnerReferences {
		if r.Controller != nil && *r.Controller && r.Kind == fleet.KindMachinePool && r.APIVersion == v1.GroupVersion.String() {
			return true
		}
	}
	return false
}

// controllerFields are the fields of a spec, or of an entry of a pool's machines, that only the
// controller reads.
var controllerFields = []string{"paused", "fingerprint"}

// document is a cluster document of the kind, named name, with spec as chalkctl reads it.
func document(kind, name string, spec any) (config.Document, error) {
	raw, err := json.Marshal(map[string]any{
		"apiVersion": fleet.APIVersion,
		"kind":       kind,
		"metadata":   map[string]any{"name": name},
		"spec":       spec,
	})
	if err != nil {
		return config.Document{}, err
	}
	// Parsed as chalkctl parses a file, so that numbers, such as those of facts, stay exact.
	parsed, err := config.Parse(bytes.NewReader(raw))
	if err != nil {
		return config.Document{}, err
	}
	d := parsed[0]
	s, _ := d.Object["spec"].(map[string]any)
	if s == nil {
		s = map[string]any{}
		d.Object["spec"] = s
	}
	chalkctlFields(s)
	machines, _ := s["machines"].(map[string]any)
	for _, m := range machines {
		if m, ok := m.(map[string]any); ok {
			chalkctlFields(m)
		}
	}
	return d, nil
}

// chalkctlFields leaves in m what chalkctl reads: no field of the controller's.
func chalkctlFields(m map[string]any) {
	for _, f := range controllerFields {
		delete(m, f)
	}
}
