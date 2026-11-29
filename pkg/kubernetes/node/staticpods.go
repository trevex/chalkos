package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	corev1 "k8s.io/api/core/v1"

	"github.com/trevex/chalkos/pkg/atomicfile"
	"github.com/trevex/chalkos/pkg/kubernetes/manifests"
)

// RenderStaticPods writes the static pods from the certificates Prepare wrote, unless etcd's
// data is missing.
func (s State) RenderStaticPods() error {
	return s.render("")
}

// RenderEtcd writes etcd's static pod alone, for a node whose etcd joins as a learner: its API
// server would not start before etcd is a voter.
func (s State) RenderEtcd() error {
	return s.render("etcd.json")
}

// RemoveStaticPods removes the static pods, so the kubelet stops the control plane.
func (s State) RemoveStaticPods() error {
	return emptyDir(s.Manifests())
}

// RefreshStaticPods renders the static pods again when they run on other certificates than the
// current ones, as chalkd's control-plane loop does when it starts. Manifests that would not
// change are not written, so no pod starts again. A preparation that runs renders them itself.
func (s State) RefreshStaticPods() error {
	unlock, err := s.lockPKI(false)
	if errors.Is(err, errPKIBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()
	if prepared, err := s.Prepared(); err != nil || !prepared {
		return err
	}
	if renders, err := s.rendersStaticPods(); err != nil || !renders {
		return err
	}
	in, err := s.podInputs()
	if err != nil {
		return err
	}
	_, err = s.refreshFrom(in)
	return err
}

// refreshFrom writes the static pods from in and the certificates in PKI when one written names
// other certificates, by their hash, than it would; wrote reports whether it did. It refuses to
// write them while etcd's data is missing.
func (s State) refreshFrom(in inputs) (wrote bool, err error) {
	pods, err := s.pods(in)
	if err != nil {
		return false, err
	}
	if stale, err := s.stale(pods); err != nil || !stale {
		return false, err
	}
	if err := s.CheckEtcdData(); err != nil {
		return false, err
	}
	return true, s.writePods(pods, "")
}

// StaticPodsStale reports whether a static pod of a node that renders them names other
// certificates, by their hash, than the control plane's current ones.
func (s State) StaticPodsStale() (bool, error) {
	if renders, err := s.rendersStaticPods(); err != nil || !renders {
		return false, err
	}
	in, err := s.podInputs()
	if err != nil {
		return false, err
	}
	pods, err := s.pods(in)
	if err != nil {
		return false, err
	}
	return s.stale(pods)
}

// stale reports whether a static pod written names other certificates, by their hash, than its
// manifest in pods.
func (s State) stale(pods map[string][]byte) (bool, error) {
	for name, data := range pods {
		rendered, err := os.ReadFile(filepath.Join(s.Manifests(), name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		want, err := certificatesHash(data)
		if err != nil {
			return false, err
		}
		got, err := certificatesHash(rendered)
		if err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}
		if got != want {
			return true, nil
		}
	}
	return false, nil
}

// rendersStaticPods reports whether the node runs the control plane's static pods: once
// bootstrapped, until it left etcd.
func (s State) rendersStaticPods() (bool, error) {
	m, _, err := s.ReadMembership()
	return m == MembershipBootstrapped, err
}

// certificatesHash returns the hash of the certificates a static pod's manifest names.
func certificatesHash(manifest []byte) (string, error) {
	var pod corev1.Pod
	if err := json.Unmarshal(manifest, &pod); err != nil {
		return "", err
	}
	return pod.Annotations[manifests.CertificatesAnnotation], nil
}

// render writes the static pods from the files Prepare wrote, or only the one in the file only
// names.
func (s State) render(only string) error {
	if err := s.CheckEtcdData(); err != nil {
		return err
	}
	in, err := s.podInputs()
	if err != nil {
		return err
	}
	return s.renderFrom(in, only)
}

// renderFrom writes the static pods from in and the certificates in PKI, or only the one in the
// file only names. The caller checks etcd's data first.
func (s State) renderFrom(in inputs, only string) error {
	pods, err := s.pods(in)
	if err != nil {
		return err
	}
	return s.writePods(pods, only)
}

// writePods writes the static pods, or only the one in the file only names.
func (s State) writePods(pods map[string][]byte, only string) error {
	if err := os.MkdirAll(s.Manifests(), 0o755); err != nil {
		return err
	}
	for name, data := range pods {
		if only != "" && name != only {
			continue
		}
		if err := atomicfile.WriteFile(filepath.Join(s.Manifests(), name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// podInputs reads the cluster file and the node's identity with the addresses Prepare picked,
// which the static pods are rendered from besides the certificates.
func (s State) podInputs() (inputs, error) {
	in, err := s.readClusterNode()
	if err != nil {
		return inputs{}, err
	}
	if in.node.IPs, err = s.ReadNodeIPs(); err != nil {
		return inputs{}, fmt.Errorf("the node's addresses: %w", err)
	}
	return in, nil
}

// pods renders the static pods, by file name, from in, the control plane's certificates in PKI and
// the initial cluster.
func (s State) pods(in inputs) (map[string][]byte, error) {
	files, err := readDir(s.PKI)
	if err != nil {
		return nil, fmt.Errorf("read the control plane's certificates: %w", err)
	}
	initialCluster, err := s.readInitialCluster()
	if err != nil {
		return nil, err
	}
	return manifests.StaticPods(in.cluster, in.node, s.PKI, files, initialCluster)
}

func readDir(dir string) (map[string][]byte, error) {
	files := map[string][]byte{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		files[rel] = data
		return nil
	})
	return files, err
}

// StaticPodCertificates are the hashes each static pod written names of the files in PKI it
// mounts, by the component it runs, as the kubelet copies them to its mirror pod; none before the
// pods are written. A manifest that names no component is an error.
func (s State) StaticPodCertificates() (map[string]string, error) {
	entries, err := os.ReadDir(s.Manifests())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	hashes := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.Manifests(), e.Name()))
		if err != nil {
			return nil, err
		}
		var pod corev1.Pod
		if err := json.Unmarshal(data, &pod); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		component := pod.Labels[manifests.LabelComponent]
		if component == "" {
			return nil, fmt.Errorf("%s names no component", e.Name())
		}
		hashes[component] = pod.Annotations[manifests.CertificatesAnnotation]
	}
	return hashes, nil
}
