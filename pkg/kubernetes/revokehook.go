package kubernetes

// RevokeHook is the built-in hook of a control plane that adds a retired node name to the names
// the API server's admission policy refuses, and deletes the name's Node. A cutoff needs nothing
// from Kubernetes: a reinstalled node keeps its name.
const RevokeHook = "revoke"

// RevokeArgs are the arguments of RevokeHook: the revocation list's entry as Kubernetes sees it.
type RevokeArgs struct {
	// Node is the name the entry is of.
	Node string `json:"node"`
	// Retired is set for a retired name; a cutoff leaves it unset.
	Retired bool `json:"retired"`
}
