// Package nativemacos 核对 Apple Silicon Mac 恢复清单并初始化空白虚拟机存储。
package nativemacos

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
)

const (
	// 25G83、26B131 的通用恢复清单分别有 26,535,137 和 31,197,074 字节。
	maxManifestBytes = 64 << 20
	maxEntries       = 16384
	manifestName     = "BuildManifest.plist"
)

// FirmwareInfo 记录清单中可选的 Mac 身份和 ZIP 声明的字节数。
type FirmwareInfo struct {
	Version, Build              string
	Products, Boards            []string
	ArchiveBytes, ExpandedBytes int64
}

// InspectIPSW 只读取 ZIP 目录和根清单。Products 和 Boards 按位置一一对应。
// 机型与板型均可留空，指定两项时必须匹配同一身份。此步骤不验证签名。
func InspectIPSW(filename, expectedProduct, expectedBoard string) (FirmwareInfo, error) {
	return inspectIPSW(context.Background(), filename, expectedProduct, expectedBoard)
}

func inspectIPSW(ctx context.Context, filename, expectedProduct, expectedBoard string) (FirmwareInfo, error) {
	var info FirmwareInfo
	if err := ctx.Err(); err != nil {
		return info, err
	}
	f, stat, err := openRegular(filename)
	if err != nil {
		return info, err
	}
	defer f.Close()
	z, err := readDirectory(ctx, f, stat.Size())
	if err != nil {
		return info, err
	}
	info, _, err = inspectDirectory(ctx, z, stat.Size(), expectedProduct, expectedBoard)
	return info, err
}

func readDirectory(ctx context.Context, r io.ReaderAt, size int64) (*zip.Reader, error) {
	src := &ipswReader{ctx: ctx, ReaderAt: r, remaining: 4 << 20}
	z, err := zip.NewReader(src, size)
	if err != nil {
		return nil, err
	}
	src.remaining = -1
	if len(z.File) > maxEntries {
		return nil, errors.New("IPSW 文件数量超限")
	}
	return z, nil
}

func inspectDirectory(ctx context.Context, z *zip.Reader, size int64, expectedProduct, expectedBoard string) (FirmwareInfo, []identity, error) {
	var info FirmwareInfo
	var entry *zip.File
	seen := make(map[string]bool, len(z.File))
	var expanded int64
	for _, file := range z.File {
		name := strings.TrimSuffix(file.Name, "/")
		key := strings.ToLower(name)
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00") || seen[key] {
			return info, nil, fmt.Errorf("IPSW 条目无效或重复 %q", file.Name)
		}
		seen[key] = true
		if file.UncompressedSize64 > uint64(128<<30-expanded) {
			return info, nil, errors.New("IPSW 展开后超过 128 GiB")
		}
		expanded += int64(file.UncompressedSize64)
		// BootabilityBrain.framework 自带符号链接。仅读取普通根清单，其他条目均不打开。
		if file.Name == manifestName && file.Mode().IsRegular() {
			entry = file
		}
	}
	if entry == nil || entry.Flags&1 != 0 || entry.UncompressedSize64 == 0 || entry.UncompressedSize64 > maxManifestBytes || entry.CompressedSize64 > maxManifestBytes {
		return info, nil, errors.New("IPSW 缺少有效的根 BuildManifest.plist 或清单超过 64 MiB")
	}
	r, err := entry.Open()
	if err != nil {
		return info, nil, err
	}
	defer r.Close()
	m, err := readManifest(io.LimitReader(r, maxManifestBytes+1), int(entry.UncompressedSize64))
	if err != nil {
		return info, nil, fmt.Errorf("读取 BuildManifest.plist 失败 %w", err)
	}
	if err := ctx.Err(); err != nil {
		return info, nil, err
	}
	if err := m.validate(&info, expectedProduct, expectedBoard); err != nil {
		return FirmwareInfo{}, nil, err
	}
	info.ArchiveBytes, info.ExpandedBytes = size, expanded
	return info, m.identities, nil
}

// ZIP64 目录会在 NewReader 返回前触发预分配，同时限制声明的记录数和实际读取量。
type ipswReader struct {
	ctx context.Context
	io.ReaderAt
	remaining int
}

func (r *ipswReader) ReadAt(p []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.remaining < 0 {
		return r.ReaderAt.ReadAt(p, off)
	}
	if len(p) > r.remaining {
		return 0, errors.New("IPSW 目录过大")
	}
	n, err := r.ReaderAt.ReadAt(p, off)
	r.remaining -= n
	if n >= 56 && string(p[:4]) == "PK\x06\x06" && binary.LittleEndian.Uint64(p[32:]) > maxEntries {
		return 0, errors.New("IPSW ZIP64 目录记录数量超限")
	}
	return n, err
}
