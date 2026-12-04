//go:build linux

package scheduler

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

func AvailableMemory() (uint64, error) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[0] != "MemAvailable:" || fields[2] != "kB" {
			continue
		}
		n, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil || n > ^uint64(0)/1024 {
			return 0, errors.New("invalid MemAvailable")
		}
		return n * 1024, nil
	}
	return 0, errors.New("MemAvailable is unavailable")
}
