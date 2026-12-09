package chalkctl

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
)

// bootstrapClientUsage is the usage of --bootstrap-client.
const bootstrapClientUsage = "PEM file of a bootstrap client, a client certificate of a Bootstrap CA and its key as chalkbuild bootstrap-ca client writes it, to present to a node in maintenance mode whose image carries that CA, besides those of the Cluster's spec.bootstrapClients; may be repeated"

// maintenanceClients are the client certificates chalkctl offers a node in maintenance mode, in
// order, with how messages name each: the bootstrap clients of the Cluster's
// spec.bootstrapClients, those of --bootstrap-client, and last the certificate of chalkctl's
// credentials. A node whose image carries a Bootstrap CA gets the first that CA issued, any other
// node the last.
type maintenanceClients struct {
	certs []tls.Certificate
	names []string
}

// maintenanceClients reads the bootstrap clients of the Cluster c, nil without cluster files, and
// of the files of --bootstrap-client, and adds the certificate of creds, when it has one.
func (a *app) maintenanceClients(c *fleet.Cluster, docs *fleet.Documents, files []string, creds *credentials) (maintenanceClients, error) {
	var m maintenanceClients
	if c != nil {
		for _, path := range c.BootstrapClientFiles() {
			if err := a.addBootstrapClient(&m, path, docs.Display(path)); err != nil {
				return m, fmt.Errorf("Cluster %s: spec.bootstrapClients: %w", c.Name(), err)
			}
		}
	}
	for _, path := range files {
		if err := a.addBootstrapClient(&m, path, path); err != nil {
			return m, fmt.Errorf("--bootstrap-client: %w", err)
		}
	}
	if creds != nil && creds.cert != nil {
		name := "chalkctl's admin certificate of the secrets file"
		if creds.secrets == nil {
			name = "the client file " + creds.configPath
		}
		m.certs = append(m.certs, *creds.cert)
		m.names = append(m.names, name)
	}
	return m, nil
}

// addressClients are the clients chalkctl offers a node that the command reaches by its address
// alone: the bootstrap clients of the Cluster that --cluster names, or of the cluster files' only
// Cluster, and of p, then the certificate of the secrets file or client file n names, when
// it names one.
func (a *app) addressClients(ctx context.Context, n flavor.NodeFlags, p pinFlags) (maintenanceClients, error) {
	var creds *credentials
	if n.Secrets.Path != "" || n.Config != "" {
		var err error
		if creds, err = a.loadCredentials(ctx, n.Secrets, n.Config); err != nil {
			return maintenanceClients{}, err
		}
	}
	docs, err := a.loadDocuments(ctx, n.ClusterFlags)
	if err != nil {
		return maintenanceClients{}, err
	}
	var c *fleet.Cluster
	if docs != nil {
		// Documents of several Clusters give none without a cluster named: the machine is of none
		// yet.
		name, err := clusterName(docs, n.ClusterFlags)
		if err != nil {
			return maintenanceClients{}, err
		}
		if c, err = chooseCluster(docs, n.ClusterFlags, nil); err != nil && name != "" {
			return maintenanceClients{}, err
		}
	}
	return a.maintenanceClients(c, docs, p.bootstrapClients, creds)
}

// addBootstrapClient adds the bootstrap client of the file at path, which messages name display.
// It warns of one that expired: a node of its Bootstrap CA refuses it then.
func (a *app) addBootstrapClient(m *maintenanceClients, path, display string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	a.warnReadable(path, "a private key")
	cert, err := tls.X509KeyPair(data, data)
	if err != nil {
		return fmt.Errorf("the bootstrap client %s: %w", display, err)
	}
	leaf, err := leafOf(cert)
	if err != nil {
		return fmt.Errorf("the bootstrap client %s: %w", display, err)
	}
	if !time.Now().Before(leaf.NotAfter) {
		fmt.Fprintf(a.stderr, "chalkctl: warning: the bootstrap client %s expired on %s; issue a new one with chalkbuild bootstrap-ca client\n", display, leaf.NotAfter.UTC().Format(time.DateOnly))
	}
	m.certs = append(m.certs, cert)
	m.names = append(m.names, fmt.Sprintf("the bootstrap client %s (%s)", leaf.Subject.CommonName, display))
	return nil
}

// trust is t offering the clients. When a node names the CAs it accepts, as one in maintenance
// mode on an image with a Bootstrap CA does, chalkctl says once on standard error which client it
// presented to node, the name or address messages give it.
func (a *app) trust(t sdk.Trust, m maintenanceClients, node string) sdk.Trust {
	if len(m.certs) == 0 {
		return t
	}
	t.ClientCertificates = m.certs
	var once sync.Once
	t.Presented = func(i int) {
		once.Do(func() {
			ca := "?"
			if leaf, err := leafOf(m.certs[i]); err == nil {
				ca = leaf.Issuer.CommonName
			}
			fmt.Fprintf(a.stderr, "chalkctl: %s accepts installers of the Bootstrap CA %s: presenting %s\n", node, ca, m.names[i])
		})
	}
	return t
}

// leafOf is the certificate of cert, parsed.
func leafOf(cert tls.Certificate) (*x509.Certificate, error) {
	if cert.Leaf != nil {
		return cert.Leaf, nil
	}
	return x509.ParseCertificate(cert.Certificate[0])
}

// bootstrapRemedy says where a bootstrap client goes, after an error that the node accepts
// installers of another Bootstrap CA.
const bootstrapRemedy = "; add a client of the node's Bootstrap CA to the Cluster's spec.bootstrapClients, or pass it with --bootstrap-client"
