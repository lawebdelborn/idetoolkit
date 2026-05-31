package watermark

import (
	"io"
	"os"
)

// openForRead exists so we can swap the file-open implementation later
// (e.g. mmap for very large files) without rippling changes through every
// client. For now it's a straight os.Open.
func openForRead(path string) (io.ReadCloser, error) {
	return os.Open(path)
}
