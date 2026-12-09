package kube

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// nonName matches the runs of characters an object name does not take.
var nonName = regexp.MustCompile(`[^a-z0-9]+`)

// ConfigObjectName is the name of the MachineConfig, and of the Secret of its values, that hold a
// config file of the cluster: the file's path relative to dir, the directory of the file that
// declares the Cluster, without its extension, lowercased, each run of characters outside
// [a-z0-9] a "-", after the cluster's name and "-". A path whose name starts with the cluster's
// name and "-" already, as chalkctl cluster export writes it, is not prefixed again.
func ConfigObjectName(cluster, dir, file string) (string, error) {
	rel, err := filepath.Rel(dir, file)
	if err != nil {
		return "", err
	}
	slug := strings.Trim(nonName.ReplaceAllString(strings.ToLower(strings.TrimSuffix(rel, filepath.Ext(rel))), "-"), "-")
	name := slug
	if !strings.HasPrefix(slug, cluster+"-") {
		name = cluster + "-" + slug
	}
	if errs := validation.IsDNS1123Subdomain(name); len(errs) > 0 {
		return "", fmt.Errorf("%s gives the object name %s, which Kubernetes refuses: %s", rel, name, strings.Join(errs, "; "))
	}
	return name, nil
}
