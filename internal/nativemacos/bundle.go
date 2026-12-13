package nativemacos

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/sparse"
	"github.com/Kuddev/sinapis/internal/vm"
)

// CreateBundle 在已有父目录下创建新设备目录。code 是运行时提供的 64 MiB
// ARM64 CODE 镜像。返回成功时，磁盘和 VARS 为空，尚未安装系统。
func CreateBundle(ctx context.Context, spec vm.Spec, code string) error {
	return createBundle(ctx, spec, code, nil)
}

func createBundle(ctx context.Context, spec vm.Spec, code string, seal func(string) error) error {
	return stageBundle(ctx, spec, code, nil, seal)
}

// CODE is copied in full. Reserve private VARS even on hosts where the
// initially blank bank happens to be sparse.
const firmwareBytes = 2 * vm.ARM64EFIFlashBytes

func stageBundle(ctx context.Context, spec vm.Spec, code string, shared *vm.SharedDiskPlan, seal func(string) error) error {
	return stageAndPublish(ctx, spec, code, shared, seal, publishBundle)
}

func stageAndPublish(ctx context.Context, spec vm.Spec, code string, shared *vm.SharedDiskPlan, seal func(string) error, publish func(string, string) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := spec.Validate(); err != nil {
		return err
	}
	if spec.NativeGuestID() != vm.MacOSARM64 || spec.DiskGiB < 1 {
		return errors.New("需要 macos-arm64 配置和正数磁盘容量")
	}
	if !filepath.IsAbs(code) || filepath.Clean(code) != code || filepath.Clean(spec.Directory) != spec.Directory {
		return errors.New("CODE 和 VM 目录需要规范的绝对路径")
	}
	if _, err := os.Lstat(spec.Directory); err == nil {
		return fmt.Errorf("VM 目录已存在 %w", os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	src, info, err := openRegular(code)
	if err != nil {
		return err
	}
	defer src.Close()
	if info.Size() != vm.ARM64EFIFlashBytes {
		return errors.New("ARM64 CODE 必须是 64 MiB 的普通文件")
	}
	parent := filepath.Dir(spec.Directory)
	dir, err := os.Lstat(parent)
	if err != nil {
		return err
	}
	if !dir.IsDir() {
		return errors.New("VM 父目录必须为普通目录")
	}
	need := uint64(firmwareBytes)
	if shared != nil {
		need += shared.RequiredBytes()
	}
	if err = host.RequireDiskBytes(parent, need); err != nil {
		return err
	}
	var stage string
	var cleanup func() error
	if shared != nil {
		stage, cleanup, err = shared.NewStage(ctx)
	} else {
		stage, err = os.MkdirTemp(parent, ".sinapis-macos-")
		cleanup = func() error { return os.RemoveAll(stage) }
	}
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, cleanup())
		}
	}()
	if shared == nil {
		if err = sparse.Create(filepath.Join(stage, "Disk.img"), int64(spec.DiskGiB)<<30); err != nil {
			return err
		}
	}
	if err = copyCode(ctx, stage, src, info); err != nil {
		return err
	}
	if err = vm.PrepareARM64UEFI(stage); err != nil {
		return err
	}
	if seal != nil {
		if err = seal(stage); err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// 首次检查之后可能已有另一个创建者完成，发布操作本身也必须排他。
	return publish(stage, spec.Directory)
}

func copyCode(ctx context.Context, stage string, src *os.File, before os.FileInfo) (err error) {
	dst, err := os.OpenFile(filepath.Join(stage, vm.ARM64EFIFirmware), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dst.Close()) }()
	for remaining := int64(vm.ARM64EFIFlashBytes); remaining > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.CopyN(dst, src, min(1<<20, remaining))
		if err != nil {
			return err
		}
		remaining -= n
	}
	after, err := src.Stat()
	if err != nil {
		return err
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return errors.New("复制时 ARM64 CODE 发生变化")
	}
	return dst.Sync()
}
