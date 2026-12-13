package vm

import (
	"errors"
	"math"
	"os"
	"path/filepath"
)

// DiskUsage describes the current root disk chain, excluding saved snapshots.
// A nil count is unknown. A fully sparse file can have a known zero count.
type DiskUsage struct {
	SharedBaseBytes   *int64 `json:"shared_base_bytes"`
	PrivateLayerBytes *int64 `json:"private_layer_bytes"`
}

type diskFile struct {
	info    os.FileInfo
	bytes   *int64
	linked  bool
	missing bool
}

func diskFileUsage(path string) diskFile {
	info, err := os.Lstat(path)
	if err != nil {
		return diskFile{missing: errors.Is(err, os.ErrNotExist)}
	}
	if !info.Mode().IsRegular() {
		return diskFile{}
	}
	n, linked, ok := diskAllocation(path, info)
	if !ok {
		return diskFile{}
	}
	return diskFile{info: info, bytes: &n, linked: linked}
}

// MeasureDiskUsage reads only bundle metadata, including while QEMU is running.
// Each VM reports the full shared chain it references, not an apportioned share.
func MeasureDiskUsage(dir string) DiskUsage {
	var usage DiskUsage
	if !filepath.IsAbs(dir) {
		return usage
	}
	layer := diskFileUsage(filepath.Join(dir, overlayName))
	raw := diskFileUsage(filepath.Join(dir, "Disk.img"))
	packed := diskFileUsage(filepath.Join(dir, PackedBase))
	clone := diskFileUsage(filepath.Join(dir, CloneBase))
	if layer.missing && packed.missing && clone.missing && raw.bytes != nil && !raw.linked {
		// A missing required overlay must not turn its backing file into a
		// private raw disk in the inventory.
		if _, err := os.Lstat(filepath.Join(dir, overlayRequired)); errors.Is(err, os.ErrNotExist) {
			return DiskUsage{SharedBaseBytes: new(int64), PrivateLayerBytes: raw.bytes}
		} else if err != nil {
			return usage
		}
	}
	if !layer.linked {
		usage.PrivateLayerBytes = layer.bytes
	}
	base := raw
	if raw.missing {
		base = packed
	} else if !packed.missing {
		return usage // Conflicting base files.
	}
	if base.bytes == nil {
		return usage
	}
	shared := *base.bytes
	if !clone.missing {
		if clone.bytes == nil {
			return usage
		}
		if !os.SameFile(base.info, clone.info) {
			if shared > math.MaxInt64-*clone.bytes {
				return usage
			}
			shared += *clone.bytes
		}
	}
	usage.SharedBaseBytes = &shared
	return usage
}
