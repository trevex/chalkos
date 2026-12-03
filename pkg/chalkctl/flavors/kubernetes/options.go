package kubernetes

import (
	"strconv"

	"github.com/spf13/pflag"
)

// UpgradeOptions registers --allow-downtime and --delete-emptydir-data of upgrade and node
// reboot, as the SDK policy's options allowDowntime and deleteEmptydirData.
func (p *Plugin) UpgradeOptions(fs *pflag.FlagSet) func() map[string]string {
	var allowDowntime, deleteEmptyDir bool
	fs.BoolVar(&allowDowntime, "allow-downtime", false, "reboot a control plane of a cluster with one or two, whose etcd loses its quorum and API server is down while it reboots")
	fs.BoolVar(&deleteEmptyDir, "delete-emptydir-data", false, "evict pods with emptyDir volumes too, deleting their data")
	return func() map[string]string {
		return map[string]string{"allowDowntime": strconv.FormatBool(allowDowntime), "deleteEmptydirData": strconv.FormatBool(deleteEmptyDir)}
	}
}

// ApplyOptions registers --allow-downtime and --allow-downgrade of config apply, as the SDK
// policy's options allowDowntime and allowDowngrade.
func (p *Plugin) ApplyOptions(fs *pflag.FlagSet) func() map[string]string {
	var allowDowntime, allowDowngrade bool
	fs.BoolVar(&allowDowntime, "allow-downtime", false, "deliver a new API server version to a control plane of a cluster with one or two, whose API may be unavailable while that control plane's API server restarts")
	fs.BoolVar(&allowDowngrade, "allow-downgrade", false, "deliver an API server one minor release older than the newest the control planes run")
	return func() map[string]string {
		return map[string]string{"allowDowntime": strconv.FormatBool(allowDowntime), "allowDowngrade": strconv.FormatBool(allowDowngrade)}
	}
}
