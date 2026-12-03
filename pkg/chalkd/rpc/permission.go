// Package rpc is what chalkd's own handlers and its flavors' handlers share to serve RPCs: the
// permission of a procedure, errors with codes and reasons, and the verified peer of a call.
package rpc

import (
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/pki"
)

// Permission is where a procedure may be called, the least role it needs, and whether the console
// may call it.
type Permission struct {
	Modes []nodev1.Mode
	Role  pki.Role
	// Console says whether the console, on chalkd's local socket, may call the procedure.
	Console Console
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
