//go:build linux

package scheduler

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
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
		membership, _ := os.ReadFile("/proc/self/cgroup")
		return availableInCgroup(os.DirFS("/sys/fs/cgroup"), string(membership), n*1024)
	}
	return 0, errors.New("MemAvailable is unavailable")
}

// memory.current includes all descendants. A launcher can have an unlimited
// scope but share a finite parent slice with unrelated builds and VMs.
func availableInCgroup(root fs.FS, membership string, free uint64) (uint64, error) {
	dir := "."
	for line := range strings.SplitSeq(membership, "\n") {
		if rel, ok := strings.CutPrefix(line, "0::/"); ok && fs.ValidPath(rel) {
			dir = rel
			break
		}
	}
	for ; ; dir = path.Dir(dir) {
		data, err := fs.ReadFile(root, path.Join(dir, "memory.max"))
		if err == nil && strings.TrimSpace(string(data)) != "max" {
			limit, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
			if err != nil {
				return 0, fmt.Errorf("invalid memory.max: %w", err)
			}
			data, err = fs.ReadFile(root, path.Join(dir, "memory.current"))
			if err != nil {
				return 0, err
			}
			used, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
			if err != nil {
				return 0, fmt.Errorf("invalid memory.current: %w", err)
			}
			stat, _ := fs.ReadFile(root, path.Join(dir, "memory.stat"))
			used -= min(used, reclaimableFile(stat))
			free = min(free, limit-min(limit, used))
		}
		if dir == "." {
			return free, nil
		}
	}
}

// The file counter includes tmpfs. Only credit inactive file pages that
// need no writeback. Missing statistics leave the full charge in use.
func reclaimableFile(stat []byte) uint64 {
	var inactive, dirty, writeback uint64
	for line := range strings.SplitSeq(string(stat), "\n") {
		name, value, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		if name != "inactive_file" && name != "file_dirty" && name != "file_writeback" {
			continue
		}
		n, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return 0
		}
		switch name {
		case "inactive_file":
			inactive = n
		case "file_dirty":
			dirty = n
		case "file_writeback":
			writeback = n
		}
	}
	inactive -= min(inactive, dirty)
	return inactive - min(inactive, writeback)
}
