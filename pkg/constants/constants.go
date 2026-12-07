// Package constants holds the values that chalkos's Nix library and its Go code share, from
// constants.json, which lib/kinds/api.nix reads too: the API groups of chalkos's kinds and their
// version, the groups the chalkos project keeps for its flavors, networkd's kinds, the patterns of names, the normalisers of uniqueness declarations and
// the shape of a change rule's reason.
package constants

import (
	_ "embed"
	"regexp"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/jsonfile"
)

//go:embed constants.json
var data []byte

type file struct {
	Version       string            `json:"version"`
	Groups        map[string]string `json:"groups"`
	FlavorGroups  []string          `json:"flavorGroups"`
	NetworkdKinds []string          `json:"networkdKinds"`
	DocumentName  string            `json:"documentName"`
	PlainName     string            `json:"plainName"`
	Normalisers   []string          `json:"normalisers"`
	Reason        string            `json:"reason"`
	ReasonForm    string            `json:"reasonForm"`
}

var shared = parse(data)

func parse(data []byte) file {
	var f file
	if err := jsonfile.DecodeStrict(data, &f); err != nil {
		panic("constants.json: " + err.Error())
	}
	return f
}

var (
	// Version is the version of chalkos's API groups.
	Version = shared.Version
	// Groups are chalkos's API groups by a short name of their own, such as core for chalkos.dev.
	Groups = shared.Groups
	// FlavorGroups are the subtrees of chalkos.dev that the chalkos project keeps for the kinds of
	// its own flavors, chalkos-router's and chalk8s's: each group and its subdomains belong to that
	// flavor, not to chalkos's core, whose groups are the rest of chalkos.dev.
	FlavorGroups = shared.FlavorGroups
	// NetworkdKinds are networkd's kinds, whose schemas come from the image's systemd.
	NetworkdKinds = shared.NetworkdKinds
	// DocumentName is a document's metadata.name, as every kind's schema holds it to the pattern.
	DocumentName = anchored(shared.DocumentName)
	// PlainName is the name of an output or a validator, which names files and directories on
	// the node and appears in commands: lower-case letters, digits and dashes.
	PlainName = anchored(shared.PlainName)
	// Normalisers are the names of the normalisers a uniqueness declaration may compare its values
	// with, which pkg/config implements.
	Normalisers = shared.Normalisers
	// Reason is the shape of a change rule's reason, NAME or domain/NAME, with the domain shaped as
	// DocumentName; its last group is NAME, the second the domain.
	Reason = anchored(shared.Reason)
	// ReasonForm tells the author of a reason of another shape what to write.
	ReasonForm = shared.ReasonForm
)

// APIVersion is the apiVersion of the group of chalkos's that Groups names group, such as
// chalkos.dev/v1alpha1 for core. It panics for a name Groups lacks.
func APIVersion(group string) string {
	g, ok := Groups[group]
	if !ok {
		panic("constants.json names no group " + group)
	}
	return g + "/" + Version
}

// CoreGroup reports whether group is chalkos.dev or one of its subdomains outside FlavorGroups:
// a group of chalkos's own kinds, which an image's extensions may not declare kinds in.
func CoreGroup(group string) bool {
	if group != "chalkos.dev" && !strings.HasSuffix(group, ".chalkos.dev") {
		return false
	}
	for _, f := range FlavorGroups {
		if group == f || strings.HasSuffix(group, "."+f) {
			return false
		}
	}
	return true
}

// anchored compiles pattern, as Nix's builtins.match reads it, to match a whole string.
func anchored(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`^(?:` + pattern + `)$`)
}
