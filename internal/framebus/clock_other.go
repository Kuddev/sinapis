//go:build !windows && !linux

package framebus

// PublicationClockNS returns zero when the host's QEMU clock is unsupported.
func PublicationClockNS() uint64 { return 0 }
