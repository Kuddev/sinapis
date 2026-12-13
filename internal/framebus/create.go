package framebus

import "os"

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
	var b *Buffer
	if err = f.Truncate(int64(size)); err == nil {
		var header [HeaderBytes]byte
		initializeHeader(header[:], width, height, stride)
		_, err = f.WriteAt(header[:], 0)
	}
	if err == nil {
		// Map the exclusively created file before closing it. Only peers
		// opening by name need to resolve and validate the path again.
		b, err = mapFrameFile(path, f.Fd(), size)
	}
	if closeErr := f.Close(); err == nil && closeErr != nil {
		b.Close()
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
		return nil, err
	}
	return b, nil
}
