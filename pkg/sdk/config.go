package sdk

import (
	"context"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/config"
)

// SlotConfig asks a node for the documents of a slot, the running image's or with staged the
// staged image's; none when the node holds none for the image.
func SlotConfig(ctx context.Context, conn *client.Conn, staged bool) (config.Redacted, error) {
	return GetConfig(ctx, conn, &nodev1.GetConfigRequest{Staged: staged})
}

// GetConfig asks a node for the documents the request names, which it serves redacted; none when
// the node holds none.
func GetConfig(ctx context.Context, conn *client.Conn, req *nodev1.GetConfigRequest) (config.Redacted, error) {
	resp, err := conn.GetConfig(ctx, req)
	if connect.CodeOf(err) == connect.CodeNotFound {
		return config.Redacted{}, nil
	}
	if err != nil {
		return config.Redacted{}, fmt.Errorf("ask for the config it holds: %w", err)
	}
	return config.ParseRedacted(strings.NewReader(resp.Documents))
}
