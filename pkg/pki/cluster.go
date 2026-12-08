package pki

import (
	"crypto/x509"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// clusterCAPrefix starts the common name of every cluster CA; the cluster and the month follow.
const clusterCAPrefix = "chalkos cluster CA "

// NewClusterCA creates a cluster's root CA: self-signed ECDSA P-256, valid for ten years, that
// issues client certificates and one CA below it, the cluster's node issuer. Its subject names the
// cluster and the month it was made, so a log line or a refusal tells clusters' CAs apart.
func NewClusterCA(cluster string, now time.Time) (CertKey, error) {
	commonName, err := clusterSubject(clusterCAPrefix, cluster, now)
	if err != nil {
		return CertKey{}, fmt.Errorf("a cluster CA %w", err)
	}
	return newRootCA(commonName, 1, now)
}

// ClusterCACluster is the cluster a cluster CA's subject names; empty for another subject.
func ClusterCACluster(cert *x509.Certificate) string {
	return subjectCluster(clusterCAPrefix, cert)
}

// clusterSubject is the common name of a CA of the cluster: the prefix, the cluster and the month
// of now.
func clusterSubject(prefix, cluster string, now time.Time) (string, error) {
	if cluster == "" || strings.ContainsFunc(cluster, unicode.IsSpace) {
		return "", fmt.Errorf("names its cluster, a name without spaces; got %q", cluster)
	}
	return prefix + cluster + " " + now.UTC().Format("2006-01"), nil
}

// subjectCluster is the cluster a common name made by clusterSubject with the prefix names; empty
// for another subject.
func subjectCluster(prefix string, cert *x509.Certificate) string {
	rest, ok := strings.CutPrefix(cert.Subject.CommonName, prefix)
	if !ok {
		return ""
	}
	cluster, month, ok := strings.Cut(rest, " ")
	if !ok || cluster == "" {
		return ""
	}
	if _, err := time.Parse("2006-01", month); err != nil {
		return ""
	}
	return cluster
}
