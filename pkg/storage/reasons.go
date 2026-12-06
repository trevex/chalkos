package storage

import (
	"github.com/chalkos-dev/chalkos/pkg/constants"
	"github.com/chalkos-dev/chalkos/pkg/reason"
)

// ReasonNoFallbackSecret is why a node refuses a new TPM2-encrypted volume that needs the fallback
// secret when the request sent none. The storage change rule that refuses so names it, and chalkd
// raises it itself where it checks a volume before the rules run.
var ReasonNoFallbackSecret = reason.Reason{Domain: constants.Groups["storage"], Name: "NO_FALLBACK_SECRET"}
