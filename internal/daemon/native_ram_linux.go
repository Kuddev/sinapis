package daemon

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func nativeRAM(memoryGiB int, _ string) (*os.File, string, error) {
	if memoryGiB == 0 {
		memoryGiB = 6
	}
	if memoryGiB < 1 || memoryGiB > 128 {
		return nil, "", fmt.Errorf("invalid native guest memory: %d GiB", memoryGiB)
	}
	fd, err := unix.MemfdCreate("sinapis-guest-ram", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, "", fmt.Errorf("create native guest memory: %w", err)
	}
	file := os.NewFile(uintptr(fd), "sinapis-guest-ram")
	err = file.Truncate(int64(memoryGiB) << 30)
	if err == nil {
		_, err = unix.FcntlInt(file.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_GROW|unix.F_SEAL_SHRINK|unix.F_SEAL_SEAL)
	}
	if err != nil {
		file.Close()
		return nil, "", fmt.Errorf("size and seal native guest memory: %w", err)
	}
	return file, "/proc/self/fd/3", nil
}
