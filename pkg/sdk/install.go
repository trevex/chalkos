package sdk

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/storage"
)

// NodeNames are the names a node's certificate carries: its name, the hostname its Host document
// gives and its static addresses.
func NodeNames(node string, docs []config.Document) pki.NodeNames {
	hostnames := []string{node}
	if h := config.Hostname(docs); h != "" && h != node {
		hostnames = append(hostnames, h)
	}
	var ips []net.IP
	for _, a := range config.StaticAddresses(docs) {
		if ip := net.ParseIP(a); ip != nil {
			ips = append(ips, ip)
		}
	}
	return pki.NodeNames{CommonName: node, DNSNames: hostnames, IPs: ips}
}

// InstallRequest is what installing a node in maintenance mode takes.
type InstallRequest struct {
	// Node is the node's name, which its node certificate carries.
	Node string
	// Cluster is the name of the node's cluster, whose part of the secrets the node's materials are
	// cut from.
	Cluster string
	// Documents are the node's config documents. Install keeps those that Flavors.NodeDocuments
	// leaves the node, so documents a caller filtered already stay the same. Secret documents
	// carry their values and no sources: the SDK resolves no sources.
	Documents []config.Document
	// Secrets are the fleet's secrets, which issue the node's certificate, its recovery key and,
	// from the cluster's part, its materials.
	Secrets clustersecrets.Secrets
	// Declarations are what the installed image declares of its managed materials, which the
	// node's materials are cut by; nil cuts none. The caller reads them from the image itself:
	// Install without Image refuses a node whose image declares materials that these do not
	// equal, and with Image takes them from the registry image's contract.
	Declarations *materials.Declarations
	// Flavors are the flavors the client knows, which check the config and give the node's role.
	Flavors flavor.Set
	// Password is the fallback secret of a config whose storage falls back to a password.
	Password string
	// Now is when the node's certificate and its materials' leaves are issued; the zero time is
	// time.Now().
	Now time.Time
	// Image, when set, is the image the node installs in place of the one it runs: its reference
	// in a registry by digest, repository@sha256:…. Install reads the image's header and contract
	// layer with the credentials Keychain resolves, refuses with ErrBootstrapRefused an image whose
	// Bootstrap CA issued none of ClientCertificates, as CheckImageBootstrapCA does, and checks the
	// config against that contract.
	// The node pulls the image with the credentials of the Registry of the reference's
	// host among Documents, writes the image into its inactive slot, has the image's own checker
	// check the config there and boots the image once it is installed. The node keeps the disk
	// layout of the image it booted from, and its chalkd translates the config with the image's
	// schemas only to plan its materials: the image's checker decides. Empty installs the
	// image the node runs.
	//
	// Two failures are left to the caller. When the image's first boot is never found healthy, the
	// node falls back to the image it booted from, installed but without a config slot for that
	// image; RollbackImage, an Upgrade that carries config or a new machine recovers it. A power
	// loss after the image is activated and before the node is marked installed boots the image
	// in maintenance mode, where the same Install repeated finishes the install.
	//
	// The caller vouches that the image fits the node, its platform and its fleet; Install does not
	// check that.
	Image string
	// ClientCertificates are those the connection presents, as Trust.ClientCertificates gave them
	// to DialMaintenance; a node that boots Image in maintenance mode must accept one of them.
	// Empty stands for an admin certificate of Secrets' OS CA.
	ClientCertificates []tls.Certificate
	// Keychain resolves the credentials Install reads Image with; nil means authn.DefaultKeychain.
	// A Cluster API provider passes the pull secrets of the machine's image here.
	Keychain authn.Keychain
	// OntoDisk installs Image onto the system disk the config names, with the image's boot
	// loader, as a node that runs the installer does; Info's Installer tells such a node. It
	// needs Image. Without it the node installs in place.
	OntoDisk bool
}

// NewInstallHeader returns the header of an install of the request: the checked config, the
// node's certificate from its cluster's node CA, the trust bundle, the fallback secret and the
// node's materials. d is what
// Check returned for r.Documents. The caller sets the target and the image; NewInstallHeader
// ignores r.Image and r.Keychain, and takes r.Documents as they are, without Flavors.NodeDocuments.
func NewInstallHeader(r InstallRequest, d Delivery) (*nodev1.InstallHeader, error) {
	now := r.Now
	if now.IsZero() {
		now = time.Now()
	}
	nodeCA, err := r.Secrets.NodeCAOf(r.Cluster)
	if err != nil {
		return nil, err
	}
	cert, err := pki.IssueNode(nodeCA, NodeNames(r.Node, r.Documents), now)
	if err != nil {
		return nil, err
	}
	trust, err := TrustBundleOf(r.Secrets, r.Cluster)
	if err != nil {
		return nil, err
	}
	fallback, err := fallbackSecret(r, d.Identity.Storage.Fallback)
	if err != nil {
		return nil, err
	}
	return &nodev1.InstallHeader{
		Config:          d.Text,
		Trust:           trust,
		NodeCertificate: []byte(cert.Certificate),
		NodeKey:         []byte(cert.Key),
		FallbackSecret:  fallback,
	}, nil
}

// DiskTarget is the target of an install onto the system disk the checked config d names.
func DiskTarget(d Delivery) *nodev1.InstallHeader_Disk {
	ref := d.Identity.Storage.Disks[storage.SystemDisk].Ref
	return &nodev1.InstallHeader_Disk{Disk: &nodev1.DiskReference{
		Path: ref.Path, Model: ref.Selector.Model, Serial: ref.Selector.Serial,
		Wwn: ref.Selector.WWN, Size: ref.Selector.Size, Type: ref.Selector.Type,
	}}
}

// fallbackSecret is the secret enrolled as the second keyslot of the node's encrypted volumes for
// the storage fallback: its derived recovery key, or the request's password.
func fallbackSecret(r InstallRequest, fallback string) (string, error) {
	switch fallback {
	case storage.FallbackNone:
		return "", nil
	case storage.FallbackRecoveryKey:
		return clustersecrets.RecoveryKey(r.Secrets.RecoverySecret, r.Node)
	case storage.FallbackPassword:
		if r.Password == "" {
			return "", fmt.Errorf("node %s unlocks with a password when its TPM fails, but the install request has none", r.Node)
		}
		return r.Password, nil
	}
	return "", fmt.Errorf("node %s has the unknown fallback %q", r.Node, fallback)
}

// Install installs the node in maintenance mode that conn reaches: in place with the image it runs
// or with r.Image, or with r.OntoDisk onto its system disk with r.Image. A config the image
// refuses, as Install checks it first or as the node checks it, is Refused. An install that failed
// continues when it is run again.
func Install(ctx context.Context, conn *client.Conn, r InstallRequest) error {
	if r.OntoDisk && r.Image == "" {
		return fmt.Errorf("install %s onto its disk: OntoDisk needs an Image; the installer installs an image from a registry", r.Node)
	}
	r.Documents = r.Flavors.NodeDocuments(r.Documents)
	var (
		c   Contract
		img *nodev1.ImageHeader
		ref string
		err error
	)
	if r.Image == "" {
		c, err = NodeContract(ctx, conn, r.Flavors, r.Node)
	} else {
		c, img, ref, err = registryImage(ctx, r)
	}
	if err != nil {
		return err
	}
	d, err := Check(ctx, c, r.Node, r.Documents)
	if err != nil {
		return fmt.Errorf("the config of %s: %w", r.Node, err)
	}
	// The node's materials are cut by declarations the caller read from the image itself, or from
	// the registry image the install reads; never by those the node reports.
	reported, err := c.Declarations()
	if err != nil {
		return err
	}
	switch {
	case r.Image != "":
		r.Declarations = reported
	case reported != nil && r.Declarations == nil:
		return fmt.Errorf("the image %s runs declares managed materials; the install request carries no declarations read from that image, so it cannot cut the node's materials", r.Node)
	case !reflect.DeepEqual(reported, r.Declarations):
		return fmt.Errorf("%s runs an image whose declarations differ from those of the install request", r.Node)
	}
	header, err := NewInstallHeader(r, d)
	if err != nil {
		return err
	}
	if r.OntoDisk {
		header.Target = DiskTarget(d)
	} else {
		header.Target = &nodev1.InstallHeader_InPlace{InPlace: &nodev1.InPlace{}}
	}
	if img != nil {
		header.Image = img
		header.Origin = &nodev1.InstallHeader_Source{Source: &nodev1.ImageSource{Source: &nodev1.ImageSource_Oci{Oci: &nodev1.RegistryImage{Reference: ref}}}}
	}
	stream, err := conn.Install(ctx)
	if err != nil {
		return err
	}
	if err := stream.Send(&nodev1.InstallRequest{Message: &nodev1.InstallRequest_Header{Header: header}}); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if _, err := stream.CloseAndReceive(); err != nil {
		return fmt.Errorf("install %s: %w", r.Node, err)
	}
	return nil
}

// InstalledAndReboots reports whether err is a node's refusal because it accepted an install and
// reboots into it, by the reason INSTALLED_AND_REBOOTS. A caller waits until the node answers from
// the installed image.
func InstalledAndReboots(err error) bool {
	return client.IsReason(err, reason.InstalledAndReboots)
}

// registryImage reads the image in a registry r.Image names, by digest: its contract, the header
// of its install, with its boot loader only onto a disk, as a node installed in place keeps its
// own, and its reference. It refuses an image whose Bootstrap CA issued none of the request's
// client certificates.
func registryImage(ctx context.Context, r InstallRequest) (Contract, *nodev1.ImageHeader, string, error) {
	if _, err := name.NewDigest(r.Image, name.StrictValidation); err != nil {
		return Contract{}, nil, "", fmt.Errorf("install %s: the image %q is no reference by digest, repository@sha256:…: %w", r.Node, r.Image, err)
	}
	kc := r.Keychain
	if kc == nil {
		kc = authn.DefaultKeychain
	}
	a, err := ociimage.Read(ctx, r.Image, kc)
	if err != nil {
		return Contract{}, nil, "", fmt.Errorf("install %s: %w", r.Node, err)
	}
	clients := r.ClientCertificates
	if len(clients) == 0 {
		admin, err := AdminCertificate(r.Secrets, "chalkos", time.Now())
		if err != nil {
			return Contract{}, nil, "", err
		}
		clients = []tls.Certificate{*admin}
	}
	if err := CheckImageBootstrapCA(a.Metadata, clients); err != nil {
		return Contract{}, nil, "", fmt.Errorf("install %s with %s: %w", r.Node, a.Reference, err)
	}
	c, err := ArtifactContract(r.Flavors, a)
	if err != nil {
		return Contract{}, nil, "", fmt.Errorf("install %s: %w", r.Node, err)
	}
	h, err := RegistryImageHeader(a, r.OntoDisk)
	if err != nil {
		return Contract{}, nil, "", fmt.Errorf("install %s: %w", r.Node, err)
	}
	return c, h, a.Reference, nil
}
