//go:build !windows

package vm

import (
	"math"
	"os"
	"syscall"
)

func diskAllocation(_ string, info os.FileInfo) (int64, bool, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink == 0 || uint64(stat.Blocks) > math.MaxInt64/512 {
		return 0, false, false
	}
	// st_blocks uses 512-byte units irrespective of the filesystem block size.
	return int64(stat.Blocks) * 512, stat.Nlink > 1, true
}
