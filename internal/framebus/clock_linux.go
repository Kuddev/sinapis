package framebus

import "golang.org/x/sys/unix"

// PublicationClockNS matches QEMU_CLOCK_REALTIME used by sinapis_display_finish.
// A zero value means that publication latency cannot be measured.
func PublicationClockNS() uint64 {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts) != nil {
		return 0
	}
	return uint64(ts.Nano())
}
