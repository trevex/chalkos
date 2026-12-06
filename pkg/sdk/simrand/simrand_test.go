package simrand

import (
	"fmt"
	"testing"
	"time"
)

// A decision depends on the seed and the key only: the same pair gives the same answer, another
// seed or key another one, and the answers spread over the range.
func TestKeyed(t *testing.T) {
	if Decide(1, "a") != Decide(1, "a") {
		t.Error("the same seed and key decided differently")
	}
	if Decide(1, "a") == Decide(2, "a") || Decide(1, "a") == Decide(1, "b") {
		t.Error("another seed or key decided the same")
	}
	r := Range{Min: 30 * time.Second, Max: 90 * time.Second}
	low, high := 0, 0
	for i := range 1000 {
		key := fmt.Sprintf("reboot/db-1#%d/boot", i)
		if d := Decide(7, key); d < 0 || d >= 1 {
			t.Fatalf("Decide(7, %q) = %v, out of [0, 1)", key, d)
		}
		d := r.Draw(7, key)
		if d < r.Min || d > r.Max {
			t.Fatalf("Draw(7, %q) = %v, out of %v", key, d, r)
		}
		if d < time.Minute {
			low++
		} else {
			high++
		}
	}
	if low < 400 || high < 400 {
		t.Errorf("1000 draws of 30s to 90s: %d below a minute, %d above", low, high)
	}
	if got := (Range{Min: time.Second}).Draw(1, "x"); got != time.Second {
		t.Errorf("a range without a maximum draws %v, want its minimum", got)
	}
}
