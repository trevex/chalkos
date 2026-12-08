package deliver

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
	"github.com/chalkos-dev/chalkos/pkg/storage"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// CheckDeclared is the preflight of a delivery to a node of c from the secrets s: it refuses an
// image ct describes that declares materials s lacks, and returns a warning for each material
// whose generation parameters changed, as sdkmaterials.CheckDeclared does. image names the image
// in messages, as ImageLabel names it. Without secrets, as with a client file, it checks nothing.
func CheckDeclared(c *Cluster, s *clustersecrets.Secrets, image string, ct sdk.Contract) (warnings []string, err error) {
	if s == nil {
		return nil, nil
	}
	d, err := ct.Declarations()
	if err != nil {
		return nil, fmt.Errorf("the image %s: %w", image, err)
	}
	return sdkmaterials.CheckDeclared(*s, SecretsCluster(c, *s), image, d)
}

// Revoked is a node whose node certificate, as it presents it, was issued before its name's
// cutoff.
type Revoked struct {
	Issued, Cutoff time.Time
}

// CheckCutoff refuses the node reached over conn while its name has a cutoff in s and the node
// certificate it presents was issued before it, unless ignore; with ignore it returns the node as
// revoked. A name without a cutoff passes, and so does every node without secrets, as with a
// client file.
func CheckCutoff(ctx context.Context, conn *client.Conn, s *clustersecrets.Secrets, node string, ignore bool) (*Revoked, error) {
	if s == nil {
		return nil, nil
	}
	cutoff, ok := s.CutoffOf(node)
	if !ok {
		return nil, nil
	}
	if len(conn.PeerCertificates()) == 0 {
		if _, err := conn.Info(ctx, &nodev1.InfoRequest{}); err != nil {
			return nil, flavor.Named(node, err)
		}
	}
	issued := pki.IssuedAt(conn.PeerCertificates()[0])
	if !issued.Before(cutoff) {
		return nil, nil
	}
	if !ignore {
		return nil, fmt.Errorf("%s is revoked: its certificate was issued %s, before the cutoff %s; pass --ignore-revoked to reach it",
			node, issued.UTC().Format(time.RFC3339), cutoff.UTC().Format(time.RFC3339))
	}
	return &Revoked{Issued: issued, Cutoff: cutoff}, nil
}

// ImageLabel names an image in the preflight's messages: its name and the first 12 hex digits of
// its root hash, when it is known.
func ImageLabel(name string, rootHash []byte) string {
	if len(rootHash) == 0 {
		return name
	}
	return fmt.Sprintf("%s@%s", name, statusview.ImageName(rootHash, "", ""))
}

// FailedUnitsWarning names the node's failed units that the trial does not leave out, which keep
// its health check from passing; "" without any. Status lists units the boot's check leaves out
// too, so this warns rather than refuses.
func FailedUnitsWarning(failed, ignore []string) string {
	var left []string
	for _, u := range failed {
		if !slices.Contains(ignore, u) {
			left = append(left, u)
		}
	}
	if len(left) == 0 {
		return ""
	}
	return "units failed already: " + strings.Join(left, ", ") + "; the trial rolls back at its deadline unless they recover, the image ignores them or --ignore-unit leaves them out"
}

// FallbackNeeded tells whether the section enrolls the fallback keyslot on a volume besides the
// existing ones, or on the volume reset recreates.
func FallbackNeeded(section storage.Section, existing []string, reset string) bool {
	if section.Fallback == storage.FallbackNone {
		return false
	}
	for name, v := range section.Volumes {
		if v.Encryption == storage.EncryptionTPM2 && (name == reset || !slices.Contains(existing, name)) {
			return true
		}
	}
	return false
}

// NodeDeclarations are the declarations the node's materials are cut by: those of the image the
// fleet documents give it, which chalkctl reads itself. The node's own contract, reported, only
// has to agree with them; a node that reports others runs another image than its pool's. A node
// whose image chalkctl cannot read gets no materials, and when it declares some, the error names
// hint as what gives chalkctl the image.
func NodeDeclarations(c *Cluster, node string, reported sdk.Contract, hint string) (*materials.Declarations, error) {
	declared, err := reported.Declarations()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", node, err)
	}
	ct, err := c.ImageContract(node)
	if err != nil {
		if declared == nil {
			return nil, nil
		}
		return nil, fmt.Errorf("%s: chalkctl cuts materials only by the declarations of an image it reads itself, and it cannot read %s's image: %w; give it %s", node, node, err, hint)
	}
	d, err := ct.Declarations()
	if err != nil {
		return nil, fmt.Errorf("%s's image: %w", node, err)
	}
	if !reflect.DeepEqual(d, declared) {
		return nil, fmt.Errorf("%s runs an image whose declarations differ from its pool's image; finish the upgrade first", node)
	}
	return d, nil
}

// SecretsCluster is the name of the cluster c in the secrets file: its name in the fleet
// documents, or, without them, the secrets file's only cluster; empty when there is none to take.
// RequireSecretsCluster refuses the case of several.
func SecretsCluster(c *Cluster, s clustersecrets.Secrets) string {
	if c != nil && c.Name() != "" {
		return c.Name()
	}
	if names := s.ClusterNames(); len(names) == 1 {
		return names[0]
	}
	return ""
}

// RequireSecretsCluster refuses a node of a cluster without a name, as without fleet documents,
// when the secrets file holds several clusters: the materials it holds for the node's cluster
// would be read as none.
func RequireSecretsCluster(c *Cluster, s clustersecrets.Secrets, node string) error {
	if names := s.ClusterNames(); (c == nil || c.Name() == "") && len(names) > 1 {
		return fmt.Errorf("the secrets file holds the clusters %s, and no fleet documents name the cluster of %s; pass --fleet, and --cluster to pick one",
			strs.And(names), node)
	}
	return nil
}

// RetiredListed refuses a cluster whose fleet documents list a retired name: a retired name is
// never issued again, so no command reaches or delivers to a node of that name.
func RetiredListed(c *Cluster, s clustersecrets.Secrets) error {
	if c.Partial() {
		return nil
	}
	for _, name := range c.NodeNames() {
		if s.IsRetired(name) {
			return fmt.Errorf("%s is retired, but %s; remove it from the fleet documents", name, declaredBy(c, name))
		}
	}
	return nil
}

// declaredBy names the document of the fleet documents that declares the node, as
// "MachinePool lab (chalkos.yaml) declares it".
func declaredBy(c *Cluster, name string) string {
	if d := c.Fleet().Declaration(name); d != "" {
		return d + " declares it"
	}
	return "the fleet documents declare it"
}
