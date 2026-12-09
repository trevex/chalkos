package operation

import (
	"cmp"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// MaterialVersion is what a run read of one managed material: the SHA-256 fingerprint of the
// value it issues or signs with, and those of the values trusted for it, sorted. An x509-ca's
// fingerprint is that of its certificate's DER, a signing key's that of its public key's PKIX
// DER. Fingerprints are "sha256:" and 12 hex digits, as the trail shows credentials. A version
// holds public values alone, so it may go into a status or a file beside the run record.
type MaterialVersion struct {
	Name   string   `json:"name"`
	Issuer string   `json:"issuer"`
	Trust  []string `json:"trust"`
}

// Versions are the versions of the materials named as a run on s reads them now, in name order:
// Issuer is the value clustersecrets.PublicValues issues from, Trust those it trusts.
func Versions(s clustersecrets.Secrets, names []string) ([]MaterialVersion, error) {
	sorted := slices.Compact(slices.Sorted(slices.Values(names)))
	out := make([]MaterialVersion, 0, len(sorted))
	for _, name := range sorted {
		issuing, trusted, err := s.PublicValues(name)
		if err != nil {
			return nil, err
		}
		v := MaterialVersion{Name: name}
		if v.Issuer, err = fingerprint(issuing); err != nil {
			return nil, fmt.Errorf("materials.%s: %w", name, err)
		}
		for _, t := range trusted {
			fp, err := fingerprint(t)
			if err != nil {
				return nil, fmt.Errorf("materials.%s: %w", name, err)
			}
			v.Trust = append(v.Trust, fp)
		}
		slices.Sort(v.Trust)
		v.Trust = slices.Compact(v.Trust)
		out = append(out, v)
	}
	return out, nil
}

// Changed are the names of the materials whose versions in recorded differ from those in now; a
// recorded material that now lacks counts as changed. A material of now that recorded lacks is
// none of the output's and does not count.
func Changed(recorded, now []MaterialVersion) []string {
	var changed []string
	for _, r := range recorded {
		i := slices.IndexFunc(now, func(n MaterialVersion) bool { return n.Name == r.Name })
		if i < 0 || now[i].Issuer != r.Issuer || !slices.Equal(now[i].Trust, r.Trust) {
			changed = append(changed, r.Name)
		}
	}
	slices.Sort(changed)
	return changed
}

// fingerprint is a public value's short fingerprint: "sha256:" and the first 12 hex digits of
// the SHA-256 of a certificate's DER or of a public key's PKIX DER.
func fingerprint(v clustersecrets.Value) (string, error) {
	block, _ := pem.Decode([]byte(cmp.Or(v.Certificate, v.PublicKey)))
	if block == nil {
		return "", errors.New("the value holds no PEM certificate or public key")
	}
	return "sha256:" + pki.Fingerprint(block.Bytes)[:12], nil
}
