package fleet

import (
	"bytes"
	"encoding/json"
)

// Encode writes fleet documents: the Fleet and each cluster with its pools, as JSON documents
// separated by ---, which YAML reads. Paths are written as the specs hold them.
func Encode(f Fleet, clusters []*Cluster) ([]byte, error) {
	var b bytes.Buffer
	write := func(v any) error {
		data, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		if b.Len() > 0 {
			b.WriteString("---\n")
		}
		b.Write(data)
		b.WriteByte('\n')
		return nil
	}
	if err := write(Document[FleetSpec]{APIVersion, KindFleet, Metadata{f.Name}, f.Spec}); err != nil {
		return nil, err
	}
	for _, c := range clusters {
		if err := write(Document[ClusterSpec]{APIVersion, KindCluster, Metadata{c.name}, c.Spec}); err != nil {
			return nil, err
		}
		for _, p := range c.Pools {
			if err := write(Document[PoolSpec]{APIVersion, KindStaticMachinePool, Metadata{p.Name}, p.Spec}); err != nil {
				return nil, err
			}
		}
	}
	return b.Bytes(), nil
}

// NewCluster is a cluster of the name for Encode, as chalklab builds the lab's.
func NewCluster(name string, spec ClusterSpec, pools []*Pool) *Cluster {
	return &Cluster{name: name, Spec: spec, Pools: pools}
}
