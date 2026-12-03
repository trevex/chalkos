package rpc

import (
	"context"
	"crypto/x509"
)

// peerKey holds the verified client certificate of a call.
type peerKey struct{}

// WithPeer is ctx with the call's verified client certificate.
func WithPeer(ctx context.Context, cert *x509.Certificate) context.Context {
	return context.WithValue(ctx, peerKey{}, cert)
}

// Peer is the call's verified client certificate; nil without one.
func Peer(ctx context.Context) *x509.Certificate {
	cert, _ := ctx.Value(peerKey{}).(*x509.Certificate)
	return cert
}

// fenceCheckKey holds the check of the fencing token a call was admitted with.
type fenceCheckKey struct{}

// WithFenceCheck is ctx of a call that chalkd admitted by its fencing token, with still, which
// refuses the call once the node accepted a newer token.
func WithFenceCheck(ctx context.Context, still func() error) context.Context {
	return context.WithValue(ctx, fenceCheckKey{}, still)
}

// FenceStill refuses a fenced call whose token is no longer the newest the node accepted, as its
// admission would now: with chalkos.dev/STALE_FENCE, or chalkos.dev/FENCE_REQUIRED for a call
// without a token. A newer token may arrive while the call waits for the lock that serialises the
// node's changes, so a handler of a fenced procedure calls it once it holds that lock and before
// it changes anything; once it has begun changing the node, it finishes. Calls that were admitted
// without a check of their token, as on the console's socket or in maintenance mode, pass.
func FenceStill(ctx context.Context) error {
	if still, ok := ctx.Value(fenceCheckKey{}).(func() error); ok {
		return still()
	}
	return nil
}
