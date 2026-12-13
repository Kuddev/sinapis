//go:build darwin

package scheduler

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func AvailableMemory() (uint64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "/usr/bin/vm_stat").Output()
	if err != nil {
		return 0, err
	}
	match := regexp.MustCompile(`page size of ([0-9]+) bytes`).FindSubmatch(data)
	if len(match) != 2 {
		return 0, errors.New("vm_stat page size unavailable")
	}
	page, err := strconv.ParseUint(string(match[1]), 10, 64)
	if err != nil || page == 0 {
		return 0, errors.New("invalid vm_stat page size")
	}
	var available uint64
	for _, line := range strings.Split(string(data), "\n") {
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if name != "Pages free" && name != "Pages inactive" && name != "Pages speculative" {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(value), "."), 10, 64)
		if err != nil {
			return 0, err
		}
		available += n
	}
	if available > ^uint64(0)/page {
		return 0, errors.New("memory count overflow")
	}
	return available * page, nil
}
