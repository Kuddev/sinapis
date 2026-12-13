//go:build linux || darwin

package host

import "golang.org/x/sys/unix"

func volumeID(directory string) (uint64, error) {
	var info unix.Stat_t
	if err := unix.Stat(directory, &info); err != nil {
		return 0, err
	}
	return uint64(info.Dev), nil
}
