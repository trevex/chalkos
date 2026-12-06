// Package rpc is what chalkd's own handlers and its flavors' handlers share to serve RPCs: the
// permission of a procedure, errors with codes and reasons, and the verified peer of a call.
package rpc

import (
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// Permission is where a procedure may be called, the least role it needs, whether the console
// may call it, and whether it changes the node, so a call in normal mode must carry a fencing
// token at least as new as the node's.
type Permission struct {
	Modes []nodev1.Mode
	Role  pki.Role
	// Console says whether the console, on chalkd's local socket, may call the procedure.
	Console Console
	// Fenced says that the procedure changes the node or its cluster: chalkd admits a call to it
	// in normal mode only with a fencing token at least as new as the one it holds, and stores a
	// newer one first. The handler calls FenceStill once it holds the lock that serialises its
	// changes and before it changes anything. The console's calls are not fenced.
	Fenced bool
	// Unfenced, of a Fenced procedure, reports whether a request changes nothing, as a dry run:
	// chalkd admits it without checking or storing its token, and FenceStill passes it. chalkd
	// then admits the procedure's calls once it read the request rather than before.
	Unfenced func(req any) bool
}

// Console is whether the console may call a procedure. The console holds no certificate: chalkd
// serves it on a socket that root alone reaches, and lets it call what a procedure's Permission
// grants it, whatever the procedure's role.
type Console int

const (
	// ConsoleDenied refuses the procedure to the console.
	ConsoleDenied Console = iota
	// ConsoleAllowed lets the console call the procedure.
	ConsoleAllowed
	// ConsoleAction lets the console call the procedure while the image allows the console's
	// actions.
	ConsoleAction
)

func (c Console) String() string {
	switch c {
	case ConsoleAllowed:
		return "allowed"
	case ConsoleAction:
		return "an action"
	}
	return "denied"
}

// The modes a procedure may be called in.
var (
	AnyMode         = []nodev1.Mode{nodev1.Mode_MODE_MAINTENANCE, nodev1.Mode_MODE_NORMAL}
	MaintenanceOnly = []nodev1.Mode{nodev1.Mode_MODE_MAINTENANCE}
	NormalOnly      = []nodev1.Mode{nodev1.Mode_MODE_NORMAL}
)
