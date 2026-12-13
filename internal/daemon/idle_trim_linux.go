package daemon

import (
	"bufio"
	"io"
	"os"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

func trimProcess(pidfd uintptr, pid int) {
	maps, err := os.Open("/proc/" + strconv.Itoa(pid) + "/maps")
	if err != nil {
		return
	}
	defer maps.Close()
	// Check liveness after opening maps: if the PID was recycled, the old
	// pidfd is already readable. The open maps file cannot follow PID reuse.
	fds := []unix.PollFd{{Fd: int32(pidfd), Events: unix.POLLIN}}
	if n, err := unix.Poll(fds, 0); err != nil || n != 0 {
		return
	}
	ranges := coldRanges(maps)
	if len(ranges) == 0 {
		return
	}
	// One best-effort hint. A restricted kernel or a partial result is final.
	unix.Syscall6(unix.SYS_PROCESS_MADVISE, pidfd, uintptr(unsafe.Pointer(&ranges[0])),
		uintptr(len(ranges)), unix.MADV_COLD, 0, 0)
}

func coldRanges(maps io.Reader) []unix.RemoteIovec {
	var ranges []unix.RemoteIovec
	scanner := bufio.NewScanner(io.LimitReader(maps, 4<<20))
	for len(ranges) < 1024 && scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 5 {
			continue
		}
		private := fields[1] == "rw-p" && fields[4] == "0" &&
			(len(fields) == 5 || fields[5] == "[heap]")
		guest := fields[1] == "rw-s" && len(fields) >= 6 && fields[5] == "/memfd:sinapis-guest-ram"
		if !private && !guest {
			continue
		}
		lo, hi, _ := strings.Cut(fields[0], "-")
		start, err1 := strconv.ParseUint(lo, 16, strconv.IntSize)
		end, err2 := strconv.ParseUint(hi, 16, strconv.IntSize)
		if err1 != nil || err2 != nil || end <= start || int(end-start) <= 0 {
			continue
		}
		ranges = append(ranges, unix.RemoteIovec{Base: uintptr(start), Len: int(end - start)})
	}
	return ranges
}
