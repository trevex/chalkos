package chalkd

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/secureboot"
	"github.com/chalkos-dev/chalkos/pkg/storage"
	"github.com/chalkos-dev/chalkos/pkg/uki"
	"github.com/chalkos-dev/chalkos/pkg/version"
)

func (s *Server) Info(ctx context.Context, _ *nodev1.InfoRequest) (*nodev1.InfoResponse, error) {
	release := readOSRelease(s.Paths.OSRelease)
	resp := &nodev1.InfoResponse{
		Mode:        s.Mode,
		ImageId:     release["IMAGE_ID"],
		Installer:   s.Installer,
		SecureBoot:  s.secureBoot(),
		Fingerprint: s.CurrentFingerprint(),
		Image:       release["CHALKOS_IMAGE"],
		Platform:    release["CHALKOS_PLATFORM"],
		Flavor:      s.flavorName(),
		// In every mode: the installer and maintenance mode load the policy too.
		ModulePolicy:   s.modulePolicyStatus(ctx),
		ChalkosVersion: version.Version,
	}
	// An image is its store's root hash; the record of installed images gives its provenance.
	if root, err := uki.RunningHash(s.Paths.Cmdline); err == nil {
		p := s.images().Of(root)
		resp.RootHash, resp.Revision, resp.Tag = root, p.Revision, p.Tag
	}
	if boot, err := s.Host.ResolvePath(s.Paths.BootDisk); err == nil {
		resp.BootDisk = boot.Device
	}
	if entries, err := os.ReadDir(s.Paths.TPM); err == nil && len(entries) > 0 {
		resp.Tpm = true
	}
	if s.Mode == normal {
		resp.NodeName, _ = s.name()
	} else {
		resp.MaintenanceGate = s.maintenanceGate()
	}
	resp.Hostname, _ = os.Hostname()
	return resp, nil
}

func (s *Server) secureBoot() nodev1.SecureBoot {
	set := func(name string) bool {
		data, err := secureboot.ReadVariable(s.Paths.EFIVars, name, secureboot.GlobalVendor)
		return err == nil && len(data) > 0 && data[0] == 1
	}
	if set("SetupMode") {
		return nodev1.SecureBoot_SECURE_BOOT_SETUP_MODE
	}
	if set("SecureBoot") {
		return nodev1.SecureBoot_SECURE_BOOT_ENABLED
	}
	return nodev1.SecureBoot_SECURE_BOOT_DISABLED
}

func readOSRelease(path string) map[string]string {
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]string{}
	}
	return uki.ParseOSRelease(string(data))
}

func (s *Server) Disks(ctx context.Context, _ *nodev1.DisksRequest) (*nodev1.DisksResponse, error) {
	disks, err := s.Host.Disks()
	if err != nil {
		return nil, fmt.Errorf("list disks: %w", err)
	}
	boot, bootErr := s.Host.ResolvePath(s.Paths.BootDisk)
	pins, err := storage.ReadPins(s.storage().PinsFile())
	if err != nil {
		return nil, err
	}
	resp := &nodev1.DisksResponse{}
	for _, d := range disks {
		disk := &nodev1.Disk{
			Name:   d.Name,
			Device: d.Device,
			Model:  d.Identity.Model,
			Size:   d.Identity.Size,
			Serial: d.Identity.Serial,
			Wwn:    d.Identity.WWN,
			Type:   d.Identity.Type,
			Path:   d.Identity.Path,
		}
		switch {
		case bootErr == nil && d.Name == boot.Name:
			disk.Usage = "boot"
		default:
			for _, name := range slices.Sorted(maps.Keys(pins.Disks)) {
				if name != storage.SystemDisk && pins.Disks[name].Identity.Same(d.Identity) {
					disk.Usage = "disk " + name
				}
			}
		}
		parts, err := s.Host.Partitions(d)
		if err != nil {
			return nil, fmt.Errorf("partitions of %s: %w", d.Device, err)
		}
		for _, p := range parts {
			disk.Partitions = append(disk.Partitions, &nodev1.Partition{
				Device:  p.Device,
				Number:  uint32(p.Number),
				Size:    p.Size,
				Type:    p.Type,
				Label:   p.Label,
				Uuid:    p.UUID,
				Content: p.Content,
			})
		}
		resp.Disks = append(resp.Disks, disk)
	}
	return resp, nil
}

// CurrentFingerprint returns the SHA-256 of the certificate chalkd serves now, which changes
// when the node certificate is renewed.
func (s *Server) CurrentFingerprint() string {
	if s.Certificate != nil {
		return s.Certificate.Fingerprint()
	}
	return s.Fingerprint
}

// maintenanceGate is whom maintenance mode accepts: the image's Bootstrap CAs' clients, or any
// client.
func (s *Server) maintenanceGate() *nodev1.MaintenanceGate {
	if len(s.BootstrapCAs) == 0 {
		return &nodev1.MaintenanceGate{Kind: nodev1.GateKind_GATE_KIND_ANY}
	}
	g := &nodev1.MaintenanceGate{Kind: nodev1.GateKind_GATE_KIND_BOOTSTRAP}
	for _, ca := range s.BootstrapCAs {
		g.BootstrapCas = append(g.BootstrapCas, &nodev1.BootstrapCA{Subject: ca.Subject.CommonName, Fingerprint: pki.Fingerprint(ca.Raw)})
	}
	return g
}
