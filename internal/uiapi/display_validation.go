package uiapi

import (
	"errors"
	"path/filepath"
	"strings"
)

func (d FrameDescriptor) Validate() error {
	if d.Path == "" || len(d.Path) > 4096 || strings.IndexByte(d.Path, 0) >= 0 || !filepath.IsAbs(d.Path) || filepath.Clean(d.Path) != d.Path {
		return errors.New("invalid shared frame path")
	}
	if d.ABIVersion != FrameABIVersion || d.Format != FrameBGRA8 || d.Generation == 0 || d.Sequence == 0 || d.Revision == 0 {
		return errors.New("invalid shared frame version or identity")
	}
	if d.Width == 0 || d.Width > 8192 || d.Height == 0 || d.Height > 8192 || d.Stride != (d.Width*4+63)&^63 {
		return errors.New("invalid shared frame dimensions or stride")
	}
	return nil
}
