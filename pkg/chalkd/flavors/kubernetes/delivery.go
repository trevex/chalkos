package kubernetes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"connectrpc.com/connect/v2"

	"github.com/trevex/chalkos/pkg/atomicfile"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/identity"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	knode "github.com/trevex/chalkos/pkg/kubernetes/node"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/kubernetes/translate"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/nodeconfig"
	"github.com/trevex/chalkos/pkg/pki"
)

var (
	_ flavor.Delivery   = (*Plugin)(nil)
	_ nodeconfig.Writer = (*Plugin)(nil)
)

// CheckIdentity refuses an identity whose Kubernetes part a node could not read, such as one
// whose addresses it could not pick by: it would run no kubelet.
func (p *Plugin) CheckIdentity(data []byte) error {
	var id identity.Identity
	if err := json.Unmarshal(data, &id); err != nil {
		return rpc.Errorf(connect.CodeInvalidArgument, "parse the identity: %w", err)
	}
	// ParseNode reports a part that does not decode.
	if _, ok, _ := k8s.NodeIdentityOf(id); !ok {
		return nil
	}
	if _, err := k8s.ParseNode(data); err != nil {
		return rpc.Errorf(connect.CodeInvalidArgument, "%w", err)
	}
	return nil
}

// Plan checks the cluster the config gives on this image and delivered materials, and, when the
// node trusts new OS CAs and keeps its materials, the node CA they hold. An install checks the
// materials alone. Every delivery records the fact of the materials STATE holds once they are
// written, so a retry of a delivery that stored them and failed before their fact records it
// without carrying them again.
func (p *Plugin) Plan(_ context.Context, d flavor.Planned) (flavor.Commit, error) {
	var c flavor.Commit
	var cluster *k8s.Cluster
	if d.Documents != nil && !d.Install {
		var err error
		if cluster, err = p.cluster(d.Documents); err != nil {
			return c, rpc.Errorf(connect.CodeInvalidArgument, "the config: %w", err)
		}
		// An image without image.json gives no cluster, and the delivery writes none.
		if cluster != nil {
			c.Config = func() error {
				if err := p.writeCluster(cluster); err != nil {
					return fmt.Errorf("write the Kubernetes cluster: %w", err)
				}
				return nil
			}
		}
	}
	if err := p.materials(d, cluster); err != nil {
		return c, err
	}
	// A control plane keeps renewing node certificates with the node CA it holds.
	if d.Materials == nil && d.Trust {
		if err := p.k.checkKeptNodeCA(d.OSCA); err != nil {
			return c, err
		}
	}
	c.State = func(stateDir string) error {
		if err := recordFact(stateDir); err != nil {
			return fmt.Errorf("record the Kubernetes materials: %w", err)
		}
		return nil
	}
	if d.ForceRenewals && d.Documents != nil {
		c.Applied = p.k.forceLeaves
	}
	return c, nil
}

// WriteConfig writes the cluster the documents give on this image as the node's cluster file,
// or removes it without documents.
func (p *Plugin) WriteConfig(docs config.Documents) error {
	var c *k8s.Cluster
	if docs != nil {
		var err error
		if c, err = p.cluster(docs); err != nil {
			// No Kubernetes side runs on settings the config does not give.
			if rerr := p.writeCluster(nil); rerr != nil {
				return errors.Join(err, rerr)
			}
			return fmt.Errorf("the node runs no Kubernetes: its stored config gives no Kubernetes cluster for this image: %w; deliver config that does with chalkctl config apply", err)
		}
	}
	return p.writeCluster(c)
}

// cluster returns the Kubernetes cluster docs give on this image, from the image's facts and the
// documents' settings; nil on an image without its image.json.
func (p *Plugin) cluster(docs config.Documents) (*k8s.Cluster, error) {
	img, err := k8s.ReadImage(p.k.o.ImageFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c, err := translate.Cluster(docs, img)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// writeCluster writes c as the node's cluster file, or removes the file for nil. A file that
// holds c already is left as it is.
func (p *Plugin) writeCluster(c *k8s.Cluster) error {
	file := p.k.o.ClusterFile
	if c == nil {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	old, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if bytes.Equal(old, data) {
		return nil
	}
	return atomicfile.WriteFile(file, data, 0o644)
}

// materials validates delivered materials for the node the identity names, and their node CA
// against the OS CAs the node trusts after the delivery; a delivery without materials keeps those
// the node holds. A delivery replaces every material, so a set that lacks one a Kubernetes node
// needs is refused. Outside an install their kind must be the cluster's: cluster, from the
// request's config, or nil to read the node's cluster file.
func (p *Plugin) materials(d flavor.Planned, cluster *k8s.Cluster) error {
	if d.Materials == nil {
		return nil
	}
	secrets, err := kpki.ReadSecrets(materials.Reader(d.Materials))
	if err != nil {
		return rpc.Errorf(connect.CodeInvalidArgument, "%w", err)
	}
	if !d.Install {
		if cluster == nil {
			c, err := p.k.cluster()
			if err != nil {
				return rpc.Errorf(connect.CodeInvalidArgument, "the materials need a Kubernetes cluster: %w", err)
			}
			cluster = &c
		}
		if secrets.Kind() != cluster.Kind {
			return rpc.Errorf(connect.CodeInvalidArgument, "the materials are a %s's, but the node's Node document gives it the type %s", kindName(secrets.Kind()), cluster.Kind)
		}
	}
	var id identity.Identity
	if err := json.Unmarshal(d.Identity, &id); err != nil {
		return rpc.Errorf(connect.CodeInvalidArgument, "parse the identity: %w", err)
	}
	k, _, err := k8s.NodeIdentityOf(id)
	if err != nil {
		return rpc.Errorf(connect.CodeInvalidArgument, "%w", err)
	}
	// A node must never run its kubelet with a certificate issued for another node.
	if k.NodeName == "" && secrets.Kind() == k8s.KindWorker {
		return rpc.Errorf(connect.CodeInvalidArgument, "the identity names no Kubernetes node, which the worker's kubelet certificate is for")
	}
	if err := secrets.Validate(secrets.Kind(), k.NodeName); err != nil {
		return rpc.Errorf(connect.CodeInvalidArgument, "%w", err)
	}
	// Certificates of another node CA would never verify against the node's OS CA.
	if secrets.NodeCA != nil {
		if err := pki.ValidateNodeCA(*secrets.NodeCA, d.OSCA); err != nil {
			return rpc.Errorf(connect.CodeInvalidArgument, "the materials' node CA: %w", err)
		}
	}
	return nil
}

// recordFact records on the STATE mounted at stateDir the fact of the Kubernetes materials it holds:
// the kind of node they are for and each material's digest, as their index gives it. A STATE
// without them gets no fact, and a fact that holds this one already is left as it is.
func recordFact(stateDir string) error {
	dir := filepath.Join(stateDir, "materials")
	held, err := materials.Open(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	secrets, err := kpki.ReadSecrets(held.Read)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// The digests have a key of their own, so no material's name can stand for the kind.
	digests := map[string]string{}
	for name, e := range held.Index.Materials {
		digests[name] = e.Digest
	}
	data, err := json.Marshal(map[string]any{"kind": secrets.Kind(), "materials": digests})
	if err != nil {
		return err
	}
	data = append(data, '\n')
	file := filepath.Join(stateDir, "kubernetes", "materials.json")
	if old, err := os.ReadFile(file); err == nil && bytes.Equal(old, data) {
		return nil
	}
	return writeFact(file, data)
}

// kindName names a kind of node in a message.
func kindName(kind string) string {
	if kind == k8s.KindControlPlane {
		return "control plane"
	}
	return kind
}

// writeFact records the Kubernetes materials' fact on STATE, in a directory only root can enter.
func writeFact(file string, data []byte) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	return atomicfile.WriteFile(file, data, 0o600)
}

// checkKeptNodeCA refuses OS CAs that the node CA a control plane holds does not chain to.
func (k *side) checkKeptNodeCA(osCA string) error {
	secrets, err := k.state.ReadSecrets()
	if errors.Is(err, knode.ErrNoMaterials) {
		return nil
	}
	if err != nil {
		return err
	}
	if secrets.NodeCA != nil {
		if err := pki.ValidateNodeCA(*secrets.NodeCA, osCA); err != nil {
			return rpc.Errorf(connect.CodeInvalidArgument, "the OS CAs do not verify the node's node CA, which it renews node certificates with: %w", err)
		}
	}
	return nil
}

// forceLeaves renews the control plane's certificates at once, on a control plane whose loop runs.
func (k *side) forceLeaves() {
	k.mu.Lock()
	leaves := k.leaves
	k.mu.Unlock()
	if leaves != nil {
		log.Print("renewing the control plane's certificates, as this test image does after each config")
		leaves.Force()
	}
}
