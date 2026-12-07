package chalkctl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/spf13/cobra"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/storage"
)

type installFlags struct {
	node                nodeFlags
	pin                 pinFlags
	image, passwordFile string
	wipeDisk            bool
	ignoreRevoked       bool
}

func (a *app) installCommand() *cobra.Command {
	f := installFlags{node: nodeFlags{needs: "install"}}
	cmd := a.command(&cobra.Command{
		Use:         "install <node>",
		Short:       "Install a node that waits in maintenance mode",
		Long:        installLong,
		Example:     installExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile, Confirms: installConfirms}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.install(ctx, f, pos) })
	fs := cmd.Flags()
	f.node.Register(fs)
	f.node.RegisterRuns(fs)
	f.pin.register(fs)
	fs.StringVar(&f.image, "image", "", "image to install when the node runs the installer: a raw image with repart-output.json and repart.d next to it, or an image directory, which chalkctl sends (default the image the node's pool names: from its directory, or from a registry, which the installer pulls)")
	fs.BoolVar(&f.wipeDisk, "wipe-disk", false, "let the installer replace whatever the target disk holds, including an installed node; without it, the installer continues an earlier install of the node or takes a disk on which blkid finds no signature, which counts as empty even when it holds data")
	registerPasswordFile(fs, &f.passwordFile)
	fs.BoolVar(&f.ignoreRevoked, "ignore-revoked", false, "keep a revoked name revoked: its cutoff moves past the certificate the install issues, where an install otherwise lets the reinstalled node in")
	return cmd
}

func (a *app) install(ctx context.Context, f installFlags, pos []string) error {
	t, err := a.target(ctx, f.node, pos[0])
	if err != nil {
		return err
	}
	if err := f.pin.validate(); err != nil {
		return err
	}
	if _, revoked := t.secrets.CutoffOf(t.name); f.ignoreRevoked && revoked {
		// The moved cutoff is pushed to the other nodes: take the run lock and a token, which
		// the installed node starts with too.
		ctx, fz, err := a.oneOff(ctx, t.nodes, f.node.NodeFlags, "install --ignore-revoked", t.nodes.names()...)
		if err != nil {
			return err
		}
		defer fz.Close()
		return a.installNode(ctx, f, t)
	}
	// The installed node starts with the fence the cluster's last command took, so it refuses
	// older executors from its first boot. Installs take no run lock, so a cluster's nodes are
	// installed side by side.
	rec, _, err := a.readRecord(f.node.NodeFlags, runsName(t.cluster))
	if err != nil {
		return err
	}
	return a.installNode(engine.Seed(ctx, rec, a.executor), f, t)
}

// installNode installs the node t with the flags f; ctx carries the fence it seeds the node with.
func (a *app) installNode(ctx context.Context, f installFlags, t *target) error {
	if err := sdk.IssuableName(t.secrets, t.name, time.Now()); err != nil {
		return err
	}
	p := f.pin
	cert := t.creds.cert
	trust := sdk.Trust{Fingerprint: p.fingerprint, Insecure: p.insecure, Source: t.source}
	conn, info, fp, err := sdk.DialMaintenance(ctx, t.addr, trust, cert)
	if p.insecure && fp != "" {
		// An insecure connection's fingerprint vouches only for the connection sdk.DialMaintenance
		// pinned it to. The secrets go over that one alone; print it whether or not the node
		// turns out installed already.
		fmt.Fprintf(a.stderr, "chalkctl: the node's certificate fingerprint is %s\n", fp)
	}
	switch {
	case errors.Is(err, sdk.ErrInstalled):
		// Warn of the installed node's release, as for any node that answers.
		t.nodes.release.check(t.name, info.GetChalkosVersion())
		if err := a.checkInstalledTrust(ctx, t); err != nil {
			return err
		}
		return fmt.Errorf("%s at %s is installed already", t.name, t.addr)
	case errors.Is(err, sdk.ErrOSCARefused):
		return fmt.Errorf("reach %s at %s: the maintenance image trusts another OS CA than the secrets file, so it refuses chalkctl's certificate; build the image and the installer media again from the current secrets.pub.json", t.name, t.addr)
	case err != nil:
		return fmt.Errorf("reach %s at %s: %w", t.name, t.addr, err)
	}
	defer conn.Close()
	t.nodes.release.check(t.name, info.GetChalkosVersion())

	var img *diskImage
	var c sdk.Contract
	var definitions map[string]string
	if !info.Installer {
		// The node runs its image already, which must be of the node's platform.
		if err := t.cluster.SamePlatform(t.name, info.Platform); err != nil {
			return err
		}
		if c, err = sdk.NodeContract(ctx, conn, t.cluster.flavors, t.name); err != nil {
			return err
		}
	} else {
		if img, err = a.installerImage(ctx, t, f.image); err != nil {
			return err
		}
		defer img.Close()
		c = *img.contract
		if err := checkInstallImage(t, img); err != nil {
			return err
		}
		// The installer runs another image than the one it installs, so it gets that image's
		// contract with the config; an image it pulls brings its contract along.
		if img.source == nil {
			if definitions, err = readDefinitions(img.definitions); err != nil {
				return err
			}
		}
	}
	label := deliver.ImageLabel(cmp.Or(c.Name, t.name+"'s image"), nil)
	if img != nil {
		label = img.label()
	}
	if err := a.checkDeclared(t.cluster, t.creds.secrets, label, c); err != nil {
		return err
	}
	d, docs, err := t.cluster.Delivery(ctx, t.name, c)
	if err != nil {
		return err
	}
	a.warnUnpinned(t.name, d)
	fallback := d.Identity.Storage.Fallback
	var password string
	if fallback == storage.FallbackPassword {
		if password, err = a.password(ctx, t, f.passwordFile); err != nil {
			return err
		}
	}
	// The wipe is confirmed with the other input before anything changes: a moved cutoff stays
	// whether or not the install goes ahead.
	wipeDisk := f.wipeDisk && img != nil
	if wipeDisk {
		if err := a.confirmWipe(ctx, t, d); err != nil {
			return err
		}
	}
	now := time.Now()
	_, revoked := t.secrets.CutoffOf(t.name)
	if f.ignoreRevoked && revoked {
		// The node's certificate is issued at now, so the cutoff moves past it before the install
		// header carries the lists.
		if _, err := a.moveCutoff(ctx, f.node.Secrets, t, now); err != nil {
			return err
		}
		// The other nodes refuse the new certificate only once they hold the moved cutoff, so
		// they get it before the install; one that does not answer gets it with its next
		// delivery.
		others := slices.DeleteFunc(t.nodes.names(), func(name string) bool { return name == t.name })
		r, err := a.pushTrust(ctx, t.nodes, t.secrets, others)
		if err != nil {
			return err
		}
		r.say(a)
		if err := r.refused(); err != nil {
			return err
		}
	}
	r := sdk.InstallRequest{Node: t.name, Cluster: secretsCluster(t.cluster, t.secrets), Documents: docs, Secrets: t.secrets, Flavors: t.cluster.flavors, Now: now, Password: password}
	recheck := func() error { return a.recheckTrust(ctx, f.node.Secrets, t) }
	if img == nil {
		// sdk.Install reads the node's contract and checks the config once more; chalkctl checked
		// it above to warn of unpinned images and learn whether the storage needs a password.
		fmt.Fprintf(a.stdout, "installing %s in place\n", t.name)
		if r.Declarations, err = deliver.NodeDeclarations(t.cluster.Cluster, t.name, c, "fleet documents that name the node's image"); err != nil {
			return err
		}
		if err := recheck(); err != nil {
			return err
		}
		err = sdk.Install(ctx, conn, r)
	} else {
		err = a.installOnto(ctx, conn, t, wipeDisk, recheck, r, d, img, definitions)
	}
	if err == nil {
		fmt.Fprintf(a.stdout, "%s is installed and reboots\n", t.name)
		if fallback == storage.FallbackRecoveryKey {
			fmt.Fprintf(a.stdout, "chalkctl recovery-key %s prints the key that unlocks it when its TPM fails\n", t.name)
		}
	}
	return err
}

// checkInstalledTrust refuses a secrets file older than the trust generation the installed node t
// holds, as a fenced command does: whoever reinstalls a node from it would deliver older lists
// and CAs. A node that does not answer Status is left to the refusal of an installed node.
func (a *app) checkInstalledTrust(ctx context.Context, t *target) error {
	generation, file := t.creds.trustGeneration()
	if generation == 0 {
		return nil
	}
	conn, err := dialInstalled(t)
	if err != nil {
		return nil
	}
	defer conn.Close()
	st, err := conn.Status(ctx, &nodev1.StatusRequest{})
	if err != nil {
		return nil
	}
	return engine.CheckTrust(generation, file, map[string]uint64{t.name: st.GetTrustState().GetGeneration()})
}

// recheckTrust refuses the install of t when the secrets file sf names moved on to a newer trust
// generation since t's secrets were read, as a revocation or retirement committed meanwhile moves
// it: the installed node would start with the lists from before, which no trust update reaches
// while it waits in maintenance mode. An install that runs again reads the file anew. The secrets
// file from standard input has no newer copy.
func (a *app) recheckTrust(ctx context.Context, sf flavor.SecretsFlags, t *target) error {
	path, err := a.secretsPath(ctx, sf)
	if err != nil || path == "-" {
		return err
	}
	_, err = a.updateSecrets(ctx, sf, func(s *clustersecrets.Secrets) error {
		if s.TrustGeneration > t.secrets.TrustGeneration {
			return fmt.Errorf("the secrets file moved on to trust generation %d while %s was being installed from generation %d, as a revocation or retirement does; nothing was installed, install it again", s.TrustGeneration, t.name, t.secrets.TrustGeneration)
		}
		return errUnchanged
	})
	return err
}

// confirmWipe asks before the installer replaces whatever the system disk of the config d holds.
func (a *app) confirmWipe(ctx context.Context, t *target, d sdk.Delivery) error {
	ref := d.Identity.Storage.Disks[storage.SystemDisk].Ref
	return a.confirm(ctx, fmt.Sprintf("with --wipe-disk, the installer replaces whatever the disk %s of the machine at %s holds, an installed node included", ref, t.addr), t.name)
}

// installOnto has the installer that conn reaches install img onto the node's system disk with
// the request r and the checked config d: from the registry the image's source names, or from
// img's files, which it sends with its contract's repart definitions, definitions. wipeDisk, which
// the caller confirmed, lets the installer replace what the disk holds; recheck refuses the
// install just before the installer gets anything.
func (a *app) installOnto(ctx context.Context, conn *client.Conn, t *target, wipeDisk bool, recheck func() error, r sdk.InstallRequest, d sdk.Delivery, img *diskImage, definitions map[string]string) error {
	var err error
	if r.Declarations, err = img.contract.Declarations(); err != nil {
		return err
	}
	header, err := sdk.NewInstallHeader(r, d)
	if err != nil {
		return err
	}
	header.WipeDisk = wipeDisk
	header.Image = img.header
	if img.source != nil {
		header.Origin = &nodev1.InstallHeader_Source{Source: img.source}
	} else {
		header.Origin = &nodev1.InstallHeader_Contract{Contract: &nodev1.ImageContract{
			SystemDefinitions: definitions, Schemas: img.contract.Image.Schemas.Files(), FlavorFacts: img.contract.Facts,
			Orchestration: img.contract.Orchestration, Hooks: img.contract.Hooks, Secrets: img.contract.Secrets,
		}}
	}
	ref := d.Identity.Storage.Disks[storage.SystemDisk].Ref
	header.Target = &nodev1.InstallHeader_Disk{Disk: &nodev1.DiskReference{
		Path: ref.Path, Model: ref.Selector.Model, Serial: ref.Selector.Serial,
		Wwn: ref.Selector.WWN, Size: ref.Selector.Size, Type: ref.Selector.Type,
	}}
	if src := img.source.GetOci().GetReference(); src != "" {
		fmt.Fprintf(a.stdout, "installing %s onto %s: %s %s, which the installer pulls from %s\n", t.name, ref, img.header.GetImageId(), img.Name(), src)
	} else {
		fmt.Fprintf(a.stdout, "installing %s onto %s from %s: %s %s, sending %s of store, hash tree, UKI and boot loader\n", t.name, ref, img.path, img.header.GetImageId(), img.Name(), binarySize(img.Size()))
	}
	if err := recheck(); err != nil {
		return err
	}
	stream, err := conn.Install(ctx)
	if err != nil {
		return err
	}
	if err := stream.Send(&nodev1.InstallRequest{Message: &nodev1.InstallRequest_Header{Header: header}}); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if img.source == nil {
		parts, done, err := img.Stream()
		if err != nil {
			return err
		}
		defer done()
		if err := engine.SendChunks(parts, func(c *nodev1.ImageChunk) error {
			return stream.Send(&nodev1.InstallRequest{Message: &nodev1.InstallRequest_Chunk{Chunk: c}})
		}, a.sendProgress(func(format string, args ...any) { fmt.Fprintf(a.stdout, format+"\n", args...) }, t.name, img.Size())); err != nil {
			return err
		}
	}
	if _, err := stream.CloseAndReceive(); err != nil {
		return fmt.Errorf("install %s: %w", t.name, err)
	}
	return nil
}

// installerImage opens path, which must carry the flavor of the node's cluster, or else the node's
// image in the fleet documents: its directory, which must hold the build its metadata.json names,
// or its OCI reference, which the installer pulls by the digest chalkctl resolved.
func (a *app) installerImage(ctx context.Context, t *target, path string) (*diskImage, error) {
	fromFleet := path == ""
	if fromFleet {
		nc, err := t.cluster.fleetImage(t.name)
		if err != nil {
			return nil, err
		}
		_, md, err := t.cluster.Image(t.name)
		if err != nil {
			return nil, err
		}
		if err := t.cluster.SameFlavor(nc, md); err != nil {
			return nil, err
		}
		if nc.ImageOCI != "" {
			return ociImage(t.cluster.flavors, nc, true)
		}
		path = nc.ImageDir
	}
	img, err := openImage(ctx, t.cluster.flavors, path, true, a.stderr)
	if err != nil {
		return nil, err
	}
	if fromFleet {
		err = t.cluster.sameBuild(t.name, img)
	} else {
		err = t.cluster.sameImageFlavor("--image "+path, img)
	}
	if err != nil {
		img.Close()
		return nil, err
	}
	return img, nil
}

// readDefinitions reads an image's repart.d files.
func readDefinitions(dir string) (map[string]string, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.conf"))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no repart definitions in %s; the image must come with its repart.d", dir)
	}
	defs := map[string]string{}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		defs[filepath.Base(p)] = string(data)
	}
	return defs, nil
}
