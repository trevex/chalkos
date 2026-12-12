package check

import (
	"encoding/json"
	"fmt"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/config/slot"
	"github.com/chalkos-dev/chalkos/pkg/identity"
)

// Translated is a config set the image accepts as a set: its documents with their defaults,
// sorted, and the identity they translate to.
type Translated struct {
	Documents config.Documents
	Identity  identity.Identity
}

// Translate checks docs as the set of the node called node, fills in their defaults and
// translates them into the node's identity. A set the image refuses is a *Refusal of StageConfig.
func (img Image) Translate(node string, docs []config.Document) (Translated, error) {
	set, id, err := config.Translate(node, docs, img.Schemas, img.Target)
	if err != nil {
		return Translated{}, &Refusal{Stage: StageConfig, Message: err.Error()}
	}
	return Translated{Documents: set.Documents(), Identity: id}, nil
}

// Stored is what the image's config slot keeps for docs, the documents as delivered: the
// documents, the same with defaults, their version, config.Hash of docs as a client computes it,
// and the identity they translate to for the node. A set the image refuses is a *Refusal of
// StageConfig.
func (img Image) Stored(node string, docs []config.Document) (slot.Stored, error) {
	version, err := config.Hash(docs)
	if err != nil {
		return slot.Stored{}, fmt.Errorf("hash the config: %w", err)
	}
	tr, err := img.Translate(node, docs)
	if err != nil {
		return slot.Stored{}, err
	}
	id, err := encodeIdentity(tr.Identity)
	if err != nil {
		return slot.Stored{}, err
	}
	return slot.Stored{Delivered: docs, Documents: tr.Documents, Version: version, Identity: id}, nil
}

// TranslateRedacted is Translate of redacted documents.
func (img Image) TranslateRedacted(node string, docs config.Redacted) (config.Redacted, identity.Identity, error) {
	set, id, err := config.TranslateRedacted(node, docs, img.Schemas, img.Target)
	if err != nil {
		return config.Redacted{}, identity.Identity{}, &Refusal{Stage: StageConfig, Message: err.Error()}
	}
	return set, id, nil
}

// CheckRedacted checks docs as a set short of the translation into a node's identity, and returns
// them with their defaults. A set the image refuses is a *Refusal of StageConfig.
func (img Image) CheckRedacted(docs config.Redacted) (config.Redacted, error) {
	set, err := config.CheckRedacted(docs, img.Schemas, img.Target)
	if err != nil {
		return config.Redacted{}, &Refusal{Stage: StageConfig, Message: err.Error()}
	}
	return set, nil
}

// encodeIdentity is id as JSON.
func encodeIdentity(id identity.Identity) ([]byte, error) {
	data, err := json.Marshal(id)
	if err != nil {
		return nil, fmt.Errorf("encode the identity: %w", err)
	}
	return data, nil
}
