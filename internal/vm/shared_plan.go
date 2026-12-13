package vm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/Kuddev/sinapis/internal/host"
)

// SharedDiskPlan pins a standalone read-only raw or packed template.
// No path from a template is used as an executable or a backing option.
type SharedDiskPlan struct {
	base                 DiskBase
	original             os.FileInfo
	source, parent, tool string
	required             uint64
}

func (p *SharedDiskPlan) RequiredBytes() uint64 { return p.required }

// Private allocation for a v3 leaf with standard 64 KiB clusters. The
// initial contiguous write budget includes L2 and 16-bit refcount growth.
// Header, refcount table and L1 remain private even for an empty leaf.
func thinBytes(virtual, writes uint64) uint64 {
	const cluster = 65536
	ceil := func(n, d uint64) uint64 { return (n + d - 1) / d }
	l1 := ceil(virtual, cluster*(cluster/8))
	data := ceil(writes, cluster)
	l2 := ceil(data, cluster/8)
	meta := 2 + ceil(l1*8, cluster) + l2
	refs := ceil(data+meta, cluster/2-1)
	return (data + meta + refs) * cluster
}

func PlanSharedDisk(ctx context.Context, source, parent, runtimeDir string, virtual, initialWrites int64) (*SharedDiskPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(source) || !filepath.IsAbs(parent) || virtual < 512 || virtual > 2048<<30 || virtual%512 != 0 || initialWrites < 0 || initialWrites > virtual {
		return nil, errors.New("共享磁盘路径、容量或增量写入预算无效")
	}
	for _, dir := range []string{source, parent} {
		if err := plainDirectory(dir, false); err != nil {
			return nil, err
		}
	}
	same, err := host.SameVolume(source, parent)
	if err != nil {
		return nil, err
	}
	if !same {
		return nil, errors.New("只读基盘与设备需要位于同一文件系统")
	}
	base, err := FindDiskBase(source)
	if err != nil {
		return nil, err
	}
	if base.VirtualBytes != virtual {
		return nil, errors.New("共享基盘容量与设备不符")
	}
	for _, name := range []string{overlayName, CloneBase, overlayRequired} {
		if _, err := os.Lstat(filepath.Join(source, name)); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("共享模板必须是独立基盘，不能忽略现有写层")
		}
	}
	path := filepath.Join(source, base.Name)
	root, err := backingFile(path)
	if err != nil {
		return nil, err
	}
	if root.info.Mode().Perm()&0222 != 0 {
		return nil, errors.New("共享基盘尚未设为只读")
	}
	tool, err := FindQEMUImg(runtimeDir, "", runtime.GOOS)
	if err != nil {
		return nil, err
	}
	tool, err = filepath.Abs(tool)
	if err != nil {
		return nil, err
	}
	if base.Format == "qcow2" {
		if _, err := inspectLayer(ctx, source, tool, base.Name, DiskBase{VirtualBytes: virtual}); err != nil {
			return nil, fmt.Errorf("压缩基盘校验失败 %w", err)
		}
	}
	plan := &SharedDiskPlan{base: base, original: root.info, source: path, parent: parent, tool: tool, required: thinBytes(uint64(virtual), uint64(initialWrites))}
	if err := host.RequireDiskBytes(parent, plan.required); err != nil {
		return nil, err
	}
	return plan, nil
}

// NewStage returns a private directory ready for firmware and atomic
// publication. On failure discard it using the returned Windows-safe cleanup.
func (p *SharedDiskPlan) NewStage(ctx context.Context) (string, func() error, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if err := host.RequireDiskBytes(p.parent, p.required); err != nil {
		return "", nil, err
	}
	stage, err := os.MkdirTemp(p.parent, ".sinapis-thin-")
	if err != nil {
		return "", nil, err
	}
	original, err := os.Lstat(stage)
	if err != nil {
		return "", nil, err
	}
	cleanup := func() error {
		now, err := os.Lstat(stage)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || !os.SameFile(original, now) {
			return errors.New("暂存目录已被替换")
		}
		files, err := os.ReadDir(stage)
		if err != nil {
			return err
		}
		links := []string{p.base.Name}
		for _, f := range files {
			if filepath.Ext(f.Name()) == ".payload" {
				links = append(links, f.Name())
			}
		}
		return removeDiskTree(stage, links...)
	}
	if err := p.populate(ctx, stage); err != nil {
		return "", nil, errors.Join(err, cleanup())
	}
	return stage, cleanup, nil
}

func (p *SharedDiskPlan) populate(ctx context.Context, stage string) error {
	path := filepath.Join(stage, p.base.Name)
	if err := os.Link(p.source, path); err != nil {
		return err
	}
	verify := func() error {
		st, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !os.SameFile(p.original, st) || st.Mode().Perm()&0222 != 0 || st.Size() != p.original.Size() || !st.ModTime().Equal(p.original.ModTime()) {
			return errors.New("共享基盘在准备期间发生变化")
		}
		return nil
	}
	if err := verify(); err != nil {
		return err
	}
	if _, err := imageCommand(ctx, stage, p.tool, "create", "-q", "-f", "qcow2", "-o", "compat=1.1,cluster_size=65536", "-F", p.base.Format, "-b", p.base.Name, overlayName); err != nil {
		return err
	}
	if err := CheckDiskOverlay(stage, p.base); err != nil {
		return err
	}
	if _, err := inspectPrivateLayer(ctx, stage, p.tool, overlayName, p.base); err != nil {
		return err
	}
	if err := verify(); err != nil {
		return err
	}
	return RequireOverlay(stage)
}

// LinkBootPayload seals only a private, verified cache entry or an already
// read-only shared one. NewStage cleanup unlinks these names safely on Windows.
func LinkBootPayload(stage, src string, verified os.FileInfo) error {
	if verified == nil || !verified.Mode().IsRegular() || filepath.Ext(src) != ".payload" {
		return errors.New("引导载荷必须是已验证的普通文件")
	}
	dst := filepath.Join(stage, filepath.Base(src))
	if err := os.Link(src, dst); err != nil {
		return err
	}
	info, err := os.Lstat(dst)
	if err != nil || !os.SameFile(verified, info) {
		return errors.Join(errors.New("引导载荷已被替换"), removeBackingLink(dst))
	}
	if err := sealBacking(dst, verified); err != nil {
		return errors.Join(err, removeBackingLink(dst))
	}
	return nil
}
