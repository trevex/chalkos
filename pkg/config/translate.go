package config

import (
	"fmt"

	"github.com/chalkos-dev/chalkos/pkg/constants"
	"github.com/chalkos-dev/chalkos/pkg/identity"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// Target is the image a set is translated for.
type Target struct {
	// Platform is the image's, as its os-release names it.
	Platform string
}

// Translate checks docs as the set of the node called name and translates them into its identity on
// the image t describes. chalkctl and chalkd both call it, so they accept the same configs.
func Translate(name string, docs []Document, schemas *schema.Schemas, t Target) (*Set, identity.Identity, error) {
	if err := t.refuseUnsupported(docs); err != nil {
		return nil, identity.Identity{}, err
	}
	set, err := checkSet(docs, schemas, true)
	if err != nil {
		return nil, identity.Identity{}, err
	}
	id, err := set.Identity(name, t.Platform)
	if err != nil {
		return nil, identity.Identity{}, err
	}
	return set, id, nil
}

// refuseUnsupported refuses what the target's platform cannot apply: on the container platform,
// Link documents, which udev applies to devices, and a container runs no udev.
func (t Target) refuseUnsupported(docs []Document) error {
	if t.Platform != constants.ContainerPlatform {
		return nil
	}
	for _, d := range docs {
		if d.APIVersion == NetworkdAPI && d.Kind == "Link" {
			return fmt.Errorf("Link/%s: Link documents are unsupported on the container platform, which runs no udev to apply them; match the container's links by name in Network documents", d.Name)
		}
	}
	return nil
}

// checkSet is newSet followed by CheckRegistries.
func checkSet(docs []Document, schemas *schema.Schemas, requireSystemDisk bool) (*Set, error) {
	set, err := newSet(docs, schemas, requireSystemDisk)
	if err != nil {
		return nil, err
	}
	if err := set.CheckRegistries(); err != nil {
		return nil, err
	}
	return set, nil
}

// Identity translates the set into the identity of the node called name on an image of the
// platform: its hostname, storage and network. name is the node's name, which its
// certificate carries; the hostname defaults to it and the storage seeds derive from it.
func (s *Set) Identity(name, platform string) (identity.Identity, error) {
	if name == "" {
		return identity.Identity{}, fmt.Errorf("the node has no name to translate its config for")
	}
	sec, err := s.storage(name)
	if err != nil {
		return identity.Identity{}, err
	}
	var networkDocs []Document
	for _, kind := range constants.NetworkdKinds {
		networkDocs = append(networkDocs, s.docs.Of(NetworkdAPI, kind)...)
	}
	id := identity.Identity{
		Hostname: name,
		Platform: platform,
		Network:  NetworkMap(networkDocs),
		Storage:  sec,
	}
	if hostDoc, ok := s.One("Host"); ok {
		var host hostSpec
		if err := hostDoc.DecodeSpec(&host); err != nil {
			return identity.Identity{}, err
		}
		if host.Hostname != nil {
			id.Hostname = *host.Hostname
		}
	}
	return id, nil
}
