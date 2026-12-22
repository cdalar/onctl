package providerfc

import (
	"bytes"
	"errors"
	"io"
	"os"
)

// CopySparse copies r to the empty file f, leaving holes for zeros: an
// image is mostly empty space, gigabytes of it.
func CopySparse(f *os.File, r io.Reader) error {
	buf, zeros := make([]byte, 64<<10), make([]byte, 64<<10)
	var size int64
	for {
		n, err := io.ReadFull(r, buf)
		if n > 0 && !bytes.Equal(buf[:n], zeros[:n]) {
			if _, err := f.WriteAt(buf[:n], size); err != nil {
				return err
			}
		}
		size += int64(n)
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return f.Truncate(size)
		}
		if err != nil {
			return err
		}
	}
}
