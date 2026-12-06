package engine

import (
	"errors"
	"io"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
)

// ChunkSize is how much of an image one install or upgrade message carries.
const ChunkSize = 1 << 20

// SendChunks sends what r holds in chunks and reports to progress, unless nil, how much it sent. A
// send that finds the stream closed ends it: the node refused the image already, and closing the
// stream returns why.
func SendChunks(r io.Reader, send func(*nodev1.ImageChunk) error, progress func(sent uint64)) error {
	buf := make([]byte, ChunkSize)
	var sent uint64
	for {
		n, rerr := io.ReadFull(r, buf)
		if n > 0 {
			if err := send(&nodev1.ImageChunk{Data: buf[:n]}); errors.Is(err, io.EOF) {
				return nil
			} else if err != nil {
				return err
			}
			sent += uint64(n)
			if progress != nil {
				progress(sent)
			}
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}
