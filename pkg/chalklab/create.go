package chalklab

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkbuild"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/contexts"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/image"
	"github.com/chalkos-dev/chalkos/pkg/imagesign"
	"github.com/chalkos-dev/chalkos/pkg/lab"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/poll"
)

// platform is the platform of the images a lab runs.
const platform = "kvm"

// Files of a lab's state directory besides those pkg/lab keeps: the lab's cluster files, and the
// client file of a lab of one cluster. A lab of several clusters keeps a client file per cluster,
// chalkctl-<cluster>.json, as clientPath names them.
const (
	fleetFile  = "chalkos.yaml"
	clientFile = "chalkctl.json"
)

// labValidity is how long the lab's client file lasts: as long as a lab may run,
// beyond chalkctl's shorter defaults, since a lab is a test cluster on the workstation that runs it.
const labValidity = "8760h"

type createFlags struct {
	lab           string
	guestForwards []string
	registry      chalkbuild.Registry
}

func (a *app) createCommand() *cobra.Command {
	var f createFlags
	cmd := a.command(&cobra.Command{
		Use:     "create",
		Short:   "Create a lab of the cluster's nodes and install them",
		Long:    createLong,
		Example: createExample,
		Args:    cli.NoArgs,
	}, func(a *app, ctx context.Context, pos []string) error { return a.create(ctx, f) })
	fs := cmd.Flags()
	fs.StringVar(&f.lab, "lab", "", "lab file naming the cluster files and the nodes the lab runs (default "+defaultLabFile+" in the current directory)")
	fs.StringArrayVar(&f.guestForwards, "guest-forward", nil, "GUEST=HOST: make a host address (a local registry, for example) reachable at a guest address of the VMs' user-mode network; may be repeated")
	f.registry.AddFlags(fs)
	return cmd
}

func (a *app) create(ctx context.Context, f createFlags) (err error) {
	code, vars := os.Getenv("CHALKLAB_OVMF_CODE"), os.Getenv("CHALKLAB_OVMF_VARS")
	if code == "" || vars == "" {
		return errors.New("CHALKLAB_OVMF_CODE and CHALKLAB_OVMF_VARS name no firmware; run chalklab from its package, which sets them")
	}
	if err := checkKVM(); err != nil {
		return err
	}
	guestForwards, err := parseGuestForwards(f.guestForwards)
	if err != nil {
		return err
	}
	l, docs, images, err := newLab(ctx, f.lab, code, guestForwards, f.registry)
	if err != nil {
		return err
	}
	clusters, err := labClusters(docs, l)
	if err != nil {
		return err
	}
	cfg, err := contexts.Load(contexts.Dir())
	if err != nil {
		return err
	}
	if err := checkContexts(cfg, l, clusters); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.Dir), 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(l.Dir, 0o700); err != nil {
		return err
	}
	// Until the supervisor runs, nothing of the lab runs, so a failed create leaves nothing behind.
	started := false
	defer func() {
		if err != nil && !started {
			os.RemoveAll(l.Dir)
		}
	}()

	fmt.Fprintf(a.stdout, "creating the lab's Secure Boot keys in %s\n", filepath.Join(l.Dir, "keys"))
	if err := a.createKeys(ctx, filepath.Join(l.Dir, "keys"), l.Name, vars); err != nil {
		return err
	}
	if err := a.prepareImages(ctx, l, images, f.registry); err != nil {
		return err
	}
	if err := prepareDisks(ctx, l); err != nil {
		return err
	}
	// The ports are picked last, so they are most likely still free when the VMs start.
	if err := assignPorts(l); err != nil {
		return err
	}
	if err := l.Write(); err != nil {
		return err
	}
	if err := writeLabDocuments(filepath.Join(l.Dir, fleetFile), docs, l); err != nil {
		return err
	}

	fmt.Fprintf(a.stdout, "starting %s\n", strings.Join(l.NodeNames(), ", "))
	started = true
	if err := a.startSupervisor(ctx, l.Dir); err != nil {
		return fmt.Errorf("%w; chalklab destroy removes what runs of the lab", err)
	}
	if err := a.setUp(ctx, l, clusters); err != nil {
		return fmt.Errorf("%w; the lab runs on: chalklab status shows it, chalklab destroy removes it", err)
	}
	return nil
}

// parseGuestForwards parses --guest-forward's GUEST=HOST pairs.
func parseGuestForwards(forwards []string) ([]lab.GuestForward, error) {
	var guestForwards []lab.GuestForward
	for _, fw := range forwards {
		guest, host, ok := strings.Cut(fw, "=")
		if !ok || guest == "" || host == "" {
			return nil, fmt.Errorf("--guest-forward %q is not GUEST=HOST", fw)
		}
		guestForwards = append(guestForwards, lab.GuestForward{Guest: guest, Host: host})
	}
	return guestForwards, nil
}

// newLab reads the lab file at path, or the default one, and its cluster files, and returns the
// lab they describe with each node's image as its pool names it. It reads images in registries
// through reg. The lab's state directory must not exist yet.
func newLab(ctx context.Context, path, code string, guestForwards []lab.GuestForward, reg chalkbuild.Registry) (*lab.Lab, *fleet.Documents, map[string]string, error) {
	if path == "" {
		path = defaultLabFile
	}
	lf, err := readLabFile(path)
	if err != nil {
		return nil, nil, nil, err
	}
	docs, err := loadDocuments(ctx, lf, reg)
	if err != nil {
		return nil, nil, nil, err
	}
	nodes, images, err := labNodes(docs, lf)
	if err != nil {
		return nil, nil, nil, err
	}
	dir, err := lab.StateDir(lf.name)
	if err != nil {
		return nil, nil, nil, err
	}
	l := &lab.Lab{Dir: dir, Name: lf.name, FirmwareCode: code, FirmwareVars: filepath.Join(dir, "keys", "OVMF_VARS.fd"), GuestForwards: guestForwards, Nodes: nodes}
	if err := l.CheckSockets(); err != nil {
		return nil, nil, nil, err
	}
	if _, err := os.Stat(dir); err == nil {
		return nil, nil, nil, fmt.Errorf("the lab %s exists in %s; chalklab destroy removes it", lf.name, dir)
	}
	return l, docs, images, nil
}

// loadDocuments loads the cluster files the lab file names. Their images in registries are read
// through reg, as chalkbuild reads them, and never as the Mirror and Registry documents say: those
// tell the lab's nodes how to pull, and chalklab runs on the operator's machine.
func loadDocuments(ctx context.Context, lf *labFile, reg chalkbuild.Registry) (*fleet.Documents, error) {
	return fleet.Load(ctx, lf.fleetFile, fleet.Options{Sources: reg.Sources})
}

// labCluster is a cluster of the lab: its name, the secrets file its Cluster names, which chalkctl
// installs its nodes and writes its client file with, the client file, the chalkctl context that
// reaches it, and the names of its nodes in the lab, whose ports the lab assigns later.
type labCluster struct {
	name, secrets, client, context string
	nodes                          []string
}

// labClusters are the clusters of the lab's nodes in name order, each with the secrets file its
// Cluster names in spec.secrets.file, which must exist: chalkctl runs several times per cluster,
// and every run reads it.
func labClusters(docs *fleet.Documents, l *lab.Lab) ([]labCluster, error) {
	byName := map[string]*labCluster{}
	for _, n := range l.Nodes {
		c, err := docs.NodeCluster(n.Name)
		if err != nil {
			return nil, err
		}
		lc, ok := byName[c.Name()]
		if !ok {
			secrets := c.SecretsFile()
			if secrets == "" {
				return nil, fmt.Errorf("Cluster %s names no secrets file in spec.secrets.file, which chalklab installs its nodes with", c.Name())
			}
			if _, err := os.Stat(secrets); err != nil {
				return nil, fmt.Errorf("the secrets file of Cluster %s: %w", c.Name(), err)
			}
			lc = &labCluster{name: c.Name(), secrets: secrets}
			byName[c.Name()] = lc
		}
		lc.nodes = append(lc.nodes, n.Name)
	}
	var clusters []labCluster
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		c := *byName[name]
		c.client = clientPath(l.Dir, name, len(byName))
		c.context = contextName(l.Name, name, len(byName))
		clusters = append(clusters, c)
	}
	return clusters, nil
}

// clientPath is the client file of a cluster of a lab of n clusters: chalkctl.json in the lab's
// state directory for a lab of one cluster, else chalkctl-<cluster>.json.
func clientPath(dir, cluster string, n int) string {
	if n == 1 {
		return filepath.Join(dir, clientFile)
	}
	return filepath.Join(dir, "chalkctl-"+cluster+".json")
}

// contextName is the chalkctl context of a cluster of the lab of that name with n clusters: the
// lab's name for a lab of one cluster, else <lab>-<cluster>.
func contextName(lab, cluster string, n int) string {
	if n == 1 {
		return lab
	}
	return lab + "-" + cluster
}

// checkContexts refuses a lab whose contexts would replace contexts of other cluster files: a
// context of the same name reaches the lab's clusters only when it reads the lab's cluster files,
// as one a destroyed lab left behind does.
func checkContexts(cfg *contexts.Config, l *lab.Lab, clusters []labCluster) error {
	docs := filepath.Join(l.Dir, fleetFile)
	for _, c := range clusters {
		if err := contexts.ValidName(c.context); err != nil {
			return fmt.Errorf("the context of the lab's cluster %s: %w", c.name, err)
		}
		x := cfg.Contexts[c.context]
		if x == nil || x.File == docs {
			continue
		}
		what := "no cluster files"
		if x.File != "" {
			what = "the cluster files " + x.File
		}
		return fmt.Errorf("chalklab registers the context %s for the lab's cluster %s, but a context %s of %s exists; chalkctl context delete %s removes it, or rename the lab in its lab file", c.context, c.name, c.context, what, c.context)
	}
	return nil
}

// registerContexts adds a chalkctl context per cluster of the lab, which reads the lab's cluster
// files and holds the cluster's client file in the lab's state directory, and makes the first
// cluster's context the current one.
func registerContexts(l *lab.Lab, clusters []labCluster) error {
	cfg, err := contexts.Load(contexts.Dir())
	if err != nil {
		return err
	}
	if err := checkContexts(cfg, l, clusters); err != nil {
		return err
	}
	docs := filepath.Join(l.Dir, fleetFile)
	for _, c := range clusters {
		if err := cfg.Set(c.context, contexts.Context{File: docs, Cluster: c.name, Client: c.client}); err != nil {
			return err
		}
	}
	cfg.Current = clusters[0].context
	return cfg.Save()
}

// deleteContexts deletes the chalkctl contexts that read the cluster files of the lab in dir and
// returns their names. The client files they hold are the lab's, which destroy removes with it.
func deleteContexts(dir string) ([]string, error) {
	cfg, err := contexts.Load(contexts.Dir())
	if err != nil {
		return nil, err
	}
	docs := filepath.Join(dir, fleetFile)
	var deleted []string
	for _, name := range cfg.Names() {
		if cfg.Contexts[name].File != docs {
			continue
		}
		if _, err := cfg.Delete(name); err != nil {
			return nil, err
		}
		deleted = append(deleted, name)
	}
	if len(deleted) == 0 {
		return nil, nil
	}
	return deleted, cfg.Save()
}

// prepareImages copies each node's image from its image directory, or from the lab's image cache
// for an image in a registry, into the lab and signs the copy with the lab's db key. images are
// the nodes' images as their pools name them, and reg reaches their registries.
func (a *app) prepareImages(ctx context.Context, l *lab.Lab, images map[string]string, reg chalkbuild.Registry) error {
	if err := os.Mkdir(filepath.Join(l.Dir, "images"), 0o700); err != nil {
		return err
	}
	for _, n := range l.Nodes {
		dir, err := a.imageDir(ctx, l, n, images[n.Name], reg)
		if err != nil {
			return fmt.Errorf("the image of %s: %w", n.Name, err)
		}
		raw := filepath.Join(l.Dir, "images", n.Name+".raw")
		fmt.Fprintf(a.stdout, "copying the image of %s from %s\n", n.Name, dir)
		if err := copyImage(ctx, dir, raw); err != nil {
			return fmt.Errorf("the image of %s: %w", n.Name, err)
		}
		if err := signImage(ctx, raw, filepath.Join(l.Dir, "images", n.Name+".json"), filepath.Join(l.Dir, "keys")); err != nil {
			return fmt.Errorf("sign the image of %s: %w", n.Name, err)
		}
	}
	return nil
}

// imageDir is the directory of a node's image: the directory its pool's image names, or for an
// image in a registry the lab's image cache, images/sha256-<hex> in its state directory, into which
// it pulls the image through reg by the digest labNodes resolved unless the cache holds it. named
// is the image as the cluster files name it, by tag or by digest.
func (a *app) imageDir(ctx context.Context, l *lab.Lab, n lab.Node, named string, reg chalkbuild.Registry) (string, error) {
	if filepath.IsAbs(n.Image) {
		return n.Image, nil
	}
	_, digest, _ := strings.Cut(n.Image, "@")
	dir := filepath.Join(l.Dir, "images", strings.Replace(digest, ":", "-", 1))
	p, err := reg.Pull(ctx, n.Image, dir, false)
	if err != nil {
		return "", err
	}
	if p.Present {
		fmt.Fprintf(a.stdout, "using cached %s\n", p.Reference)
	} else {
		fmt.Fprintf(a.stdout, "pulled %s as %s\n", named, p.Reference)
	}
	return dir, nil
}

// prepareDisks creates each node's disks: the first an overlay on the node's image, the others
// empty.
func prepareDisks(ctx context.Context, l *lab.Lab) error {
	for _, n := range l.Nodes {
		if err := os.Mkdir(filepath.Join(l.Dir, n.Name), 0o700); err != nil {
			return err
		}
		if err := lab.CreateOverlay(ctx, filepath.Join(l.Dir, "images", n.Name+".raw"), l.DiskPath(n, 0), n.Disks[0].Size); err != nil {
			return err
		}
		for i, d := range n.Disks[1:] {
			if err := lab.CreateDisk(ctx, l.DiskPath(n, i+1), d.Size); err != nil {
				return err
			}
		}
	}
	return nil
}

// assignPorts picks a free port on 127.0.0.1 for each node's chalkd and for each further port the
// lab file forwards.
func assignPorts(l *lab.Lab) error {
	var err error
	for i := range l.Nodes {
		n := &l.Nodes[i]
		if n.ChalkdPort, err = lab.FreePort(); err != nil {
			return err
		}
		for j := range n.Forwards {
			if n.Forwards[j].Host, err = lab.FreePort(); err != nil {
				return err
			}
		}
	}
	return nil
}

// labNodes returns the VMs of the lab file's nodes in name order, each with its pool's image,
// which must be a kvm image, and each node's image as the cluster files name it. A VM's
// image is the image's directory, or its reference in a registry pinned to the digest its tag
// resolves to, once per reference. The lab file gives a VM its MAC address and machine, else its
// type's defaults.
func labNodes(docs *fleet.Documents, lf *labFile) ([]lab.Node, map[string]string, error) {
	images := map[string]string{}
	macs := map[string]string{}
	var nodes []lab.Node
	for _, name := range slices.Sorted(maps.Keys(lf.nodes)) {
		m := lf.nodes[name]
		c, err := docs.NodeCluster(name)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", lf.path, err)
		}
		nc, err := c.Node(name)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", lf.path, err)
		}
		md, err := nc.Resolve()
		if err != nil {
			return nil, nil, err
		}
		if md.Platform != platform {
			return nil, nil, fmt.Errorf("chalklab runs %s images, but the image %s of %s is built for %s", platform, nc.ImageName, name, md.Platform)
		}
		image, named := nc.ImageDir, nc.ImageDir
		if nc.ImageOCI != "" {
			a, err := nc.Artifact()
			if err != nil {
				return nil, nil, err
			}
			image, named = a.Reference, nc.ImageOCI
		}
		hw, err := net.ParseMAC(m.MAC)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: the MAC address of %s: %w", lf.path, name, err)
		}
		mac := hw.String()
		// The I/G bit of the first octet marks a group address, which is no valid address of a NIC.
		if hw[0]&1 != 0 {
			return nil, nil, fmt.Errorf("%s: the MAC address %s of %s is a multicast address; a NIC's address has the lowest bit of its first octet clear, such as 52:54:00:…", lf.path, mac, name)
		}
		if other, ok := macs[mac]; ok {
			return nil, nil, fmt.Errorf("%s gives %s and %s the same MAC address %s", lf.path, other, name, mac)
		}
		macs[mac] = name
		n := lab.Node{Name: name, Image: image, MAC: mac, MemoryMB: 2048, CPUs: 2, Disks: []lab.Disk{{Size: "16G"}}}
		if m.Memory != 0 {
			n.MemoryMB = m.Memory
		}
		if m.CPUs != 0 {
			n.CPUs = m.CPUs
		}
		if len(m.Disks) > 0 {
			n.Disks = nil
			for _, d := range m.Disks {
				n.Disks = append(n.Disks, lab.Disk{Size: d.Size, Serial: d.Serial})
			}
		}
		for _, p := range m.Forwards {
			if p == lab.ChalkdPort {
				return nil, nil, fmt.Errorf("%s: chalklab forwards port %d of %s to its chalkd already", lf.path, p, name)
			}
			n.Forwards = append(n.Forwards, lab.Forward{Guest: p})
		}
		nodes = append(nodes, n)
		images[name] = named
	}
	return nodes, images, nil
}

// writeLabDocuments writes the cluster files chalkctl reaches the lab with: the lab file's, their
// paths absolute so they read the same from the lab's state directory, their images in a registry
// pinned to the digests the lab's nodes booted, and of their nodes those the lab runs, at their
// forwarded ports. A pool without such nodes is left out, and so is a cluster without pools.
func writeLabDocuments(path string, docs *fleet.Documents, l *lab.Lab) error {
	running := map[string]lab.Node{}
	for _, n := range l.Nodes {
		running[n.Name] = n
	}
	var clusters []*fleet.Cluster
	for _, name := range docs.ClusterNames() {
		c, _ := docs.Cluster(name)
		spec := c.Spec
		spec.Images = maps.Clone(c.Spec.Images)
		var pools []*fleet.Pool
		for _, p := range c.Pools {
			q := *p
			q.Spec.Machines = map[string]fleet.Machine{}
			for name, m := range p.Spec.Machines {
				n, ok := running[name]
				if !ok {
					continue
				}
				m.Address = "127.0.0.1:" + strconv.Itoa(n.ChalkdPort)
				q.Spec.Machines[name] = m
				if src := spec.Images[p.Spec.ImageName].Source; src.OCI != "" {
					spec.Images[p.Spec.ImageName] = fleet.Image{Source: fleet.ImageSource{OCI: n.Image}}
				}
			}
			if len(q.Spec.Machines) > 0 {
				pools = append(pools, &q)
			}
		}
		if len(pools) > 0 {
			clusters = append(clusters, c.With(spec, pools))
		}
	}
	data, err := fleet.Encode(clusters...)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// rawAndPartitions finds the raw image in an image directory, or takes the file given, and the
// partition table describing it: repart-output.json next to a raw image, or an ISO's .json.
func rawAndPartitions(path string) (raw, partitions string, err error) {
	if raw, err = image.FindRaw(path); err != nil {
		return "", "", err
	}
	if _, err := os.Stat(raw + ".json"); err == nil {
		return raw, raw + ".json", nil
	}
	return raw, filepath.Join(filepath.Dir(raw), "repart-output.json"), nil
}

// copyImage copies the raw image of an image directory without materialising its holes, and its
// partition table to a .json file next to the copy.
func copyImage(ctx context.Context, src, dst string) error {
	raw, partitions, err := rawAndPartitions(src)
	if err != nil {
		return err
	}
	if err := lab.CopySparse(ctx, raw, dst); err != nil {
		return err
	}
	data, err := os.ReadFile(partitions)
	if err != nil {
		return err
	}
	return os.WriteFile(strings.TrimSuffix(dst, ".raw")+".json", data, 0o644)
}

// signImage signs the boot loader and the UKIs on the ESP of a raw image with the lab's db key.
func signImage(ctx context.Context, raw, partitions, keys string) error {
	parts, err := image.ReadPartitions(partitions)
	if err != nil {
		return err
	}
	esp, err := image.FindPartition(parts, "esp")
	if err != nil {
		return err
	}
	return imagesign.SignImage(raw, esp.Offset, filepath.Join(keys, "db.key"), filepath.Join(keys, "db.crt"))
}

// startSupervisor starts the lab's supervisor in a session of its own, so it outlives this
// command and the terminal, and waits until it runs every VM.
func (a *app) startSupervisor(ctx context.Context, dir string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(dir, "supervisor.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(self, a.superviseArgs(dir)...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start the supervisor: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	errNotReady := errors.New("the lab is not ready")
	err = poll.Until(ctx, "", 2*time.Minute, 100*time.Millisecond, func(context.Context) error {
		if lab.Ready(dir) {
			return nil
		}
		select {
		case err := <-exited:
			out, _ := os.ReadFile(log.Name())
			return poll.Permanent{Err: fmt.Errorf("the supervisor ended: %v: %s", err, bytes.TrimSpace(out))}
		default:
			return errNotReady
		}
	})
	switch {
	case err == nil || !errors.Is(err, errNotReady):
		return err
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return fmt.Errorf("the supervisor did not start the VMs in 2 minutes; see %s", log.Name())
}

// maintenanceRE is chalkd's line on the console in maintenance mode.
var maintenanceRE = regexp.MustCompile(`maintenance mode.*certificate fingerprint ([0-9a-f]{64})`)

// setUp writes an admin client file per cluster, registers a chalkctl context per cluster and
// installs every node with its cluster's secrets file. Polls use the client file, so an encrypted
// secrets file is decrypted once per command rather than per poll. A client file lasts
// labValidity.
func (a *app) setUp(ctx context.Context, l *lab.Lab, clusters []labCluster) error {
	docs := filepath.Join(l.Dir, fleetFile)
	for _, c := range clusters {
		args := []string{"client", "new", "--name", "chalklab", "--role", "admin", "--ttl", labValidity, "--out", c.client}
		if err := a.chalkctl(ctx, a.stdout, append(args, c.flags(docs)...)...); err != nil {
			return err
		}
	}
	if err := registerContexts(l, clusters); err != nil {
		return err
	}
	nodes := map[string]lab.Node{}
	for _, n := range l.Nodes {
		nodes[n.Name] = n
	}
	for _, c := range clusters {
		for _, name := range c.nodes {
			n := nodes[name]
			fmt.Fprintf(a.stdout, "waiting for %s to come up in maintenance mode\n", n.Name)
			fp, err := a.maintenance(ctx, l, n)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s runs in maintenance mode with the certificate fingerprint %s\n", n.Name, fp)
			if err := a.chalkctl(ctx, a.stdout, append([]string{"install", n.Name, "--fingerprint", fp}, c.flags(docs)...)...); err != nil {
				return fmt.Errorf("install %s: %w", n.Name, err)
			}
		}
	}
	a.printNext(l, clusters)
	return nil
}

// flags are chalkctl's flags that run a command on the cluster: the lab's cluster files, the
// cluster and its secrets file.
func (c labCluster) flags(docs string) []string {
	return []string{"--file", docs, "--cluster", c.name, "--secrets", c.secrets}
}

// printNext prints the commands that use the lab through the contexts chalklab registered, the
// first of which is current, and how to upgrade with a signed copy of an image. chalkos.yaml in
// the working directory beats the current context, so beside one each chalkctl command names its
// context.
func (a *app) printNext(l *lab.Lab, clusters []labCluster) {
	current := clusters[0].context
	fmt.Fprintf(a.stdout, "\nthe lab %s runs %s\n", l.Name, strings.Join(l.NodeNames(), ", "))
	flag := ""
	if _, err := os.Stat(fleet.DefaultFile); err == nil {
		flag = " --context " + current
		fmt.Fprintf(a.stdout, "context %s is now current, but ./%s beats it in this directory; try chalkctl status%s\n", current, fleet.DefaultFile, flag)
	} else {
		fmt.Fprintf(a.stdout, "context %s is now current; try chalkctl status\n", current)
	}
	for _, c := range clusters[1:] {
		fmt.Fprintf(a.stdout, "context %s reaches the cluster %s; try chalkctl status --context %s\n", c.context, c.name, c.context)
	}
	upgrade := "chalkctl upgrade --image <signed dir>" + flag
	if len(clusters) > 1 {
		upgrade = "chalkctl upgrade --image <signed dir> --context <context>"
	}
	fmt.Fprintf(a.stdout, "chalklab status shows the lab, and chalklab destroy removes it with its contexts.\n")
	fmt.Fprintf(a.stdout, "The lab's cluster files name unsigned images, which its firmware refuses; upgrade with a\ncopy signed by the lab's db key:\n  chalklab sign <image dir> --out <signed dir>\n  %s\n", upgrade)
}

// maintenance waits until a node runs in maintenance mode and its chalkd answers with the
// certificate whose fingerprint the console printed, and returns that fingerprint.
func maintenance(ctx context.Context, l *lab.Lab, n lab.Node) (string, error) {
	fp, err := maintenanceFingerprint(ctx, l, n)
	if err != nil {
		return "", err
	}
	// QEMU accepts the forwarded port before chalkd listens behind it.
	if err := chalkdAnswers(ctx, "127.0.0.1:"+strconv.Itoa(n.ChalkdPort), fp); err != nil {
		return "", fmt.Errorf("%s: %w", n.Name, err)
	}
	return fp, nil
}

// maintenanceFingerprint waits for a node's chalkd to come up in maintenance mode, and returns
// the fingerprint of the certificate it prints on the console. It reads the console log alone, so
// QMP stays free for others.
func maintenanceFingerprint(ctx context.Context, l *lab.Lab, n lab.Node) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	c := l.VMConfig(n)
	if !lab.Running(c) {
		return "", fmt.Errorf("the VM of %s does not run; its console is in %s", n.Name, c.ConsolePath())
	}
	console, stop, err := lab.FollowConsole(c.ConsolePath())
	if err != nil {
		return "", err
	}
	defer stop()
	m, err := console.WaitFor(ctx, maintenanceRE)
	if err != nil {
		return "", fmt.Errorf("%s did not come up in maintenance mode: %w; its console is in %s", n.Name, err, c.ConsolePath())
	}
	return m[1], nil
}

// chalkdAnswers waits until chalkd answers at addr with the certificate of the fingerprint. It
// only reads the certificate, which the fingerprint the console printed verifies.
func chalkdAnswers(ctx context.Context, addr, fingerprint string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	return poll.UntilDone(ctx, "", 2*time.Second, func(ctx context.Context) error {
		d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13}}
		conn, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			return fmt.Errorf("chalkd at %s did not answer: %w", addr, err)
		}
		certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
		conn.Close()
		if len(certs) > 0 && pki.Fingerprint(certs[0].Raw) == fingerprint {
			return nil
		}
		return poll.Permanent{Err: fmt.Errorf("chalkd at %s serves another certificate than the one its console names", addr)}
	})
}

// kvmDevice is the device the lab's VMs run on.
var kvmDevice = "/dev/kvm"

// checkKVM fails unless this user may run VMs on KVM: without it QEMU would emulate the CPU, far
// too slowly for a cluster.
func checkKVM() error {
	f, err := os.OpenFile(kvmDevice, os.O_RDWR, 0)
	switch {
	case err == nil:
		return f.Close()
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%s does not exist: chalklab runs its VMs on KVM, which needs an x86-64 machine with virtualization enabled in its firmware and the kvm module loaded", kvmDevice)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("you may not open %s: chalklab runs its VMs on KVM; join the kvm group, as users.users.<you>.extraGroups = [ \"kvm\" ] does on NixOS, and log in again", kvmDevice)
	}
	return fmt.Errorf("open %s, which chalklab runs its VMs on (KVM): %w", kvmDevice, err)
}
