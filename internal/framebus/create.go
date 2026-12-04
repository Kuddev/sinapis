package framebus

import (
	"os"
)

// Create initializes only the header on the Go heap. Pixel storage belongs to
// the shared file mapping and is committed by the native producer as needed.
func Create(path string, width, height int) (*Buffer, error) {
	stride, size, err := Layout(width, height)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		f.Close()
		if !ok {
			os.Remove(path)
		}
	}()
	if err = f.Truncate(int64(size)); err != nil {
		return nil, err
	}
	var header [HeaderBytes]byte
	initializeHeader(header[:], width, height, stride)
	if _, err = f.WriteAt(header[:], 0); err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	b, err := Open(path)
	if err != nil {
		return nil, err
	}
	ok = true
	return b, nil
}
