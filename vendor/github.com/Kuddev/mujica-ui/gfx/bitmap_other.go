//go:build !windows

package gfx

// NativeBitmap is empty on platforms using stream uploads exclusively.
type NativeBitmap struct{}
