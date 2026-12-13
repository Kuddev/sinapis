//go:build !windows

package vm

import (
	"math"
	"os"
	"syscall"
)

type diskIdentity struct{}

func inventoryDisk(path string) diskFile { return diskFileUsage(path) }
func sameDisk(a, b diskFile) bool        { return os.SameFile(a.info, b.info) }

func diskAllocation(_ string, info os.FileInfo) diskFile {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink == 0 || uint64(stat.Blocks) > math.MaxInt64/512 {
		return diskFile{}
	}
	// st_blocks uses 512-byte units irrespective of the filesystem block size.
	n := int64(stat.Blocks) * 512
	return diskFile{info: info, bytes: &n, linked: stat.Nlink > 1}
}
