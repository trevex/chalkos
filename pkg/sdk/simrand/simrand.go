// Package simrand makes the simulator's random decisions keyed: each is a function of the seed
// and a stable name of the decision point, such as "reboot/db-3#1/boot", and not of how many
// numbers were drawn before it. Goroutine order then does not change a run's outcome, and
// removing one decision leaves every other unchanged.
package simrand

import (
	"crypto/sha256"
	"encoding/binary"
	"time"
)

// uint64Of is the decision of key under seed as 64 random bits.
func uint64Of(seed uint64, key string) uint64 {
	h := sha256.New()
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], seed)
	h.Write(b[:])
	h.Write([]byte(key))
	return binary.BigEndian.Uint64(h.Sum(nil))
}

// Decide is a number in [0, 1) that depends only on seed and key. A decision that happens with
// probability p is Decide(seed, key) < p.
func Decide(seed uint64, key string) float64 {
	return float64(uint64Of(seed, key)>>11) / (1 << 53)
}

// Range is a range of durations, Min to Max inclusive.
type Range struct{ Min, Max time.Duration }

// Draw is a duration of r for key under seed, at nanosecond resolution: Min when Max is not
// above it.
func (r Range) Draw(seed uint64, key string) time.Duration {
	if r.Max <= r.Min {
		return r.Min
	}
	return r.Min + time.Duration(uint64Of(seed, key)%uint64(r.Max-r.Min+1))
}
