package labtest

import (
	"encoding/binary"
	"testing"
	"time"
)

// An answer is a stratum 1 server's of the request's version, which carries the request's transmit
// time as its origin time and the times given.
func TestNTPResponse(t *testing.T) {
	request := make([]byte, 48)
	request[0] = 4<<3 | 3 // version 4, client mode
	copy(request[40:], "transmit")
	at := time.Date(2026, 12, 6, 12, 0, 0, 500_000_000, time.UTC)
	r := ntpResponse(request, at, at.Add(time.Second))
	if r[0] != 4<<3|4 || r[1] != 1 || string(r[24:32]) != "transmit" {
		t.Errorf("header %x, origin %q", r[:4], r[24:32])
	}
	const unixToNTP = 2208988800
	if got := binary.BigEndian.Uint32(r[32:]); got != uint32(at.Unix()+unixToNTP) {
		t.Errorf("receive seconds %d", got)
	}
	if got := binary.BigEndian.Uint32(r[44:]); got != 1<<31 {
		t.Errorf("transmit fraction %#x, want half a second", got)
	}
}
