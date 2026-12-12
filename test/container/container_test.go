// Package container runs a node of the container platform in Docker: chalkctl node state writes
// its state, the test image's OCI image runs it unprivileged, or privileged when
// CHALKOS_CONTAINER_PRIVILEGED is 1, and chalkctl operates it until chalkd refuses what a container
// cannot do. The flake's app container-test runs it with CHALKOS_CONTAINER_IMAGE, the output of
// the test image of the container platform, CHALKLAB_CHALKCTL and CHALKLAB_SECRETS; without them
// the test is skipped.
package container

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/lab/labtest"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// clusterFiles name n1 of the cluster test, whose secrets CHALKLAB_SECRETS holds, on the test
// image; the test passes its address.
const clusterFiles = `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: test}
spec:
  images:
    test-container: {source: {directory: images/test-container}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: containers}
spec:
  clusterRef: {name: test}
  imageName: test-container
  machines:
    n1: {files: [n1.yaml]}
`

func TestContainerNode(t *testing.T) {
	image := os.Getenv("CHALKOS_CONTAINER_IMAGE")
	if image == "" {
		t.Skip("CHALKOS_CONTAINER_IMAGE names no image of the container platform; nix run .#container-test runs this test")
	}
	privileged := os.Getenv("CHALKOS_CONTAINER_PRIVILEGED") == "1"
	// chalkctl's runs and contexts stay out of the user's.
	t.Setenv("CHALKOSRUNSDIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CHALKOSCONTEXT", "")
	before := hostState(t)

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "chalkos.yaml"), clusterFiles)
	writeNode(t, dir, "hello from a container")
	if err := os.MkdirAll(filepath.Join(dir, "images"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(image, "image"), filepath.Join(dir, "images", "test-container")); err != nil {
		t.Fatal(err)
	}
	chalkctl := func(args ...string) (string, error) {
		return labtest.Chalkctl(t, append(args, "--file", filepath.Join(dir, "chalkos.yaml"), "--secrets", os.Getenv("CHALKLAB_SECRETS"))...)
	}

	state := filepath.Join(dir, "state")
	out, err := chalkctl("node", "state", "n1", "--out", state)
	if err != nil || !strings.Contains(out, "n1: wrote an installed state for image test-container (container, root hash ") {
		t.Fatalf("node state: %v", err)
	}
	c := start(t, filepath.Join(image, "oci"), state, privileged)
	node := func(args ...string) (string, error) { return chalkctl(append(args, "--address", "n1="+c.addr)...) }
	conn := c.dial(t)

	out, err = node("status", "n1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"n1: healthy", "platform container", "module policy: not applicable", "time: the host's clock"} {
		if !strings.Contains(out, want) {
			t.Errorf("status holds no %q", want)
		}
	}

	writeNode(t, dir, "hello again from a container")
	if out, err := node("apply", "n1"); err != nil || !strings.Contains(out, "restarted chalktest-motd.service") {
		t.Fatalf("apply: %v", err)
	}
	if out, err := node("logs", "n1", "--unit", "chalktest-motd.service"); err != nil || !strings.Contains(out, "hello again from a container") {
		t.Errorf("logs: %v", err)
	}
	if out, err := node("config", "rollback", "n1"); err != nil || !strings.Contains(out, " again") {
		t.Errorf("config rollback: %v", err)
	}

	// A restart of the container is its reboot: another boot ID, and a journal of this start alone.
	first := bootID(t, conn)
	c.restart(t)
	conn = c.dial(t)
	if bootID(t, conn) == first {
		t.Error("the restarted container kept its boot ID")
	}
	if out, err := node("logs", "n1", "--unit", "chalkd.service"); err != nil || strings.Count(out, "normal mode;") != 1 {
		t.Errorf("the journal of this start holds %d starts of chalkd: %v", strings.Count(out, "normal mode;"), err)
	}
	// The machine ID on STATE outlives the start, so journald keeps one directory on VAR, a tmpfs in
	// a privileged container.
	if !privileged {
		if dirs := journalDirs(t, c.name); len(dirs) != 1 {
			t.Errorf("/var/log/journal holds %q, want one machine's directory", dirs)
		}
	}

	// TestContainerRefusals of chalkd covers every refusal; one call and two commands show them
	// over the wire.
	if _, err := conn.ResetVolume(context.Background(), &nodev1.ResetVolumeRequest{Volume: "var"}); !client.IsReason(err, reason.UnsupportedOnPlatform) {
		t.Errorf("ResetVolume = %v, want UNSUPPORTED_ON_PLATFORM", err)
	}
	if out, err := node("disks", "n1"); err == nil || !strings.Contains(out, "disk listing is unsupported on the container platform") {
		t.Errorf("disks: %v", err)
	}
	if out, err := node("node", "reboot", "n1"); err == nil || !strings.Contains(out, "reboot is unsupported on the container platform: restart the container instead") {
		t.Errorf("node reboot: %v", err)
	}

	docker(t, "rm", "-f", c.name)
	if after := hostState(t); !maps.Equal(before, after) {
		t.Errorf("the container changed its host: %v, then %v", before, after)
	}
}

// container is a started container: its name, and where chalkd is published on the host.
type container struct{ name, addr string }

// start loads the OCI image the stream program writes and starts n1 from it with the state, in
// volumes the test removes.
func start(t *testing.T, stream, state string, privileged bool) container {
	t.Helper()
	tag := load(t, stream)
	name := "chalkos-test-" + randomHex(t)
	stateVolume, varVolume := name+"-state", name+"-var"
	docker(t, "volume", "create", stateVolume)
	t.Cleanup(func() { quiet("volume", "rm", "-f", stateVolume) })
	// docker cp writes the state into the volume as root, who owns STATE in the container, through
	// a container that writes nothing else; the node's own has a read-only root.
	copier := name + "-copy"
	docker(t, "create", "--name", copier, "-v", stateVolume+":/state", tag)
	docker(t, "cp", state+"/.", copier+":/state")
	docker(t, "rm", copier)
	args := []string{"create", "--name", name, "--hostname", "n1", "--cgroupns=private", "--tty", "--read-only",
		"--tmpfs", "/run:nosuid,nodev,noexec", "--tmpfs", "/tmp:nosuid,nodev,noexec",
		"-v", stateVolume + ":/state", "-p", "127.0.0.1::50000"}
	if privileged {
		// systemd makes /var/empty immutable in a privileged container, which would keep its volume
		// from being removed.
		args = append(args, "--privileged", "--tmpfs", "/var:nosuid,nodev,noexec")
	} else {
		docker(t, "volume", "create", varVolume)
		t.Cleanup(func() { quiet("volume", "rm", "-f", varVolume) })
		// Docker's AppArmor profile, on hosts that have AppArmor such as CI's Ubuntu runners, denies
		// the mounts of container-init and systemd; elsewhere the option changes nothing.
		args = append(args, "--cap-add", "SYS_ADMIN", "--cap-add", "NET_ADMIN", "--security-opt", "apparmor=unconfined",
			"-v", varVolume+":/var")
	}
	docker(t, append(args, tag)...)
	t.Cleanup(func() { quiet("rm", "-f", name) })
	c := container{name: name}
	c.restart(t)
	return c
}

// restart starts the container, or stops and starts it again, and reads the port it publishes
// chalkd on, which Docker picks again at each start.
func (c *container) restart(t *testing.T) {
	t.Helper()
	docker(t, "restart", c.name)
	c.addr = strings.TrimSpace(docker(t, "port", c.name, "50000/tcp"))
}

// dial connects to n1 as an admin once it answers as an installed node.
func (c container) dial(t *testing.T) *client.Conn {
	t.Helper()
	secrets, err := labtest.ReadSecrets()
	if err != nil {
		t.Fatal(err)
	}
	cert := labtest.ClientCertificate(t, pki.RoleAdmin)
	var conn *client.Conn
	testwait.Eventually(t, "n1 answers as an installed node", func() bool {
		conn, _, err = sdk.DialInstalled(context.Background(), c.addr, secrets, "n1", cert)
		return err == nil
	})
	t.Cleanup(conn.Close)
	return conn
}

func bootID(t *testing.T, conn *client.Conn) string {
	t.Helper()
	st, err := conn.Status(context.Background(), &nodev1.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return st.GetBoot().GetBootId()
}

// journalDirs are the directories in the container's /var/log/journal, one for each machine ID.
func journalDirs(t *testing.T, name string) []string {
	t.Helper()
	out, err := exec.Command("docker", "cp", name+":/var/log/journal", "-").Output()
	if err != nil {
		t.Fatalf("docker cp: %v", err)
	}
	var dirs []string
	r := tar.NewReader(bytes.NewReader(out))
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return dirs
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeDir && strings.Count(strings.TrimSuffix(h.Name, "/"), "/") == 1 {
			dirs = append(dirs, h.Name)
		}
	}
}

// load runs the stream program into docker load and returns the image's name and tag.
func load(t *testing.T, stream string) string {
	t.Helper()
	cmd := exec.Command(stream)
	cmd.Stderr = os.Stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	load := exec.Command("docker", "load")
	load.Stdin = pipe
	out, err := load.CombinedOutput()
	// A docker load that read none of the stream leaves the program blocked on the pipe.
	pipe.Close()
	if werr := cmd.Wait(); err != nil || werr != nil {
		t.Fatalf("docker load: %v, %v: %s", err, werr, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	tag, ok := strings.CutPrefix(lines[len(lines)-1], "Loaded image: ")
	if !ok {
		t.Fatalf("docker load printed %q", out)
	}
	t.Cleanup(func() { quiet("rmi", tag) })
	return tag
}

// hostState is what a privileged container could change of its host's kernel: the core pattern
// and the state of each hardware watchdog.
func hostState(t *testing.T) map[string]string {
	t.Helper()
	watchdogs, _ := filepath.Glob("/sys/class/watchdog/watchdog*/state")
	state := map[string]string{}
	for _, path := range append([]string{"/proc/sys/kernel/core_pattern"}, watchdogs...) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		state[path] = strings.TrimSpace(string(data))
	}
	return state
}

func writeNode(t *testing.T, dir, message string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "n1.yaml"), "apiVersion: storage.chalkos.dev/v1alpha1\nkind: SystemDisk\nmetadata: {name: system}\nspec: {disk: {path: /dev/null}, encryption: {mode: none, fallback: none}}\n---\napiVersion: motd.example.org/v1alpha1\nkind: Motd\nmetadata: {name: motd}\nspec: {message: "+message+"}\n")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// quiet runs docker for a cleanup, whose failure leaves something behind and fails nothing.
func quiet(args ...string) { _ = exec.Command("docker", args...).Run() }

func randomHex(t *testing.T) string {
	t.Helper()
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b[:])
}
