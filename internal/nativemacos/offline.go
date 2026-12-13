package nativemacos

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/vm"
)

// OfflineOptions selects boot payloads and, optionally, a standalone
// read-only template. InitialWriteBytes is the expected contiguous delta
// in the guest disk. Cached payloads are never counted as guest writes.
type OfflineOptions struct {
	CacheDir          string
	Components        []Component
	SharedBaseDir     string
	InitialWriteBytes int64
}

type OfflinePlan struct {
	BootPlan
	CachePeakBytes, CacheGrowthBytes uint64
	FirmwareBytes, PrivateDiskBytes  uint64
	SameVolume                       bool
	shared                           *vm.SharedDiskPlan
}

// Address cache entries by image identity, never by an archive-supplied path.
func (p Payload) CacheName() string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%#v", p.Image)))
	return fmt.Sprintf("%x.payload", sum)
}

func (r *IPSW) PlanOffline(ctx context.Context, spec vm.Spec, opts OfflineOptions) (OfflinePlan, error) {
	var plan OfflinePlan
	if err := ctx.Err(); err != nil {
		return plan, err
	}
	if err := spec.Validate(); err != nil {
		return plan, err
	}
	if spec.NativeGuestID() != vm.MacOSARM64 || spec.Model != r.product || spec.Version != r.Info.Version || spec.Build != r.Info.Build || spec.DiskGiB < 1 {
		return plan, errors.New("恢复身份、版本、构建号或容量与设备配置不符")
	}
	virtual := int64(spec.DiskGiB) << 30
	if opts.InitialWriteBytes < 0 || opts.InitialWriteBytes > virtual {
		return plan, errors.New("增量写入预算超出虚拟磁盘容量")
	}
	if _, err := os.Lstat(spec.Directory); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return plan, err
	}
	parent := filepath.Dir(spec.Directory)
	for _, dir := range []string{parent, opts.CacheDir} {
		st, err := os.Lstat(dir)
		if err != nil {
			return plan, err
		}
		if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || !st.IsDir() {
			return plan, errors.New("设备父目录和组件缓存须为普通目录的规范绝对路径")
		}
	}
	boot, err := r.BootPlan(opts.Components...)
	if err != nil {
		return plan, err
	}
	plan.BootPlan = boot
	plan.FirmwareBytes = firmwareBytes
	plan.PrivateDiskBytes = uint64(opts.InitialWriteBytes)
	if opts.SharedBaseDir != "" {
		plan.shared, err = vm.PlanSharedDisk(ctx, opts.SharedBaseDir, parent, spec.Runtime, virtual, opts.InitialWriteBytes)
		if err != nil {
			return OfflinePlan{}, err
		}
		plan.PrivateDiskBytes = plan.shared.RequiredBytes()
	}
	// One active inflater at a time. Its temporary compressed bytes are
	// reclaimed before the next component or the device directory is created.
	for _, p := range boot.Payloads {
		x, err := r.extraction(p.Component, filepath.Join(opts.CacheDir, p.CacheName()), "")
		if err != nil {
			return OfflinePlan{}, err
		}
		if _, ok, err := r.existing(ctx, x); err != nil {
			return OfflinePlan{}, err
		} else if ok {
			continue
		}
		prefix, err := x.prefix()
		if err != nil {
			return OfflinePlan{}, err
		}
		growth := uint64(max(0, p.Bytes-prefix))
		peak := growth
		if x.compressed {
			peak = uint64(p.Bytes + p.CompressedBytes - prefix)
		}
		plan.CachePeakBytes = max(plan.CachePeakBytes, plan.CacheGrowthBytes+peak)
		plan.CacheGrowthBytes += growth
	}
	plan.SameVolume, err = host.SameVolume(parent, opts.CacheDir)
	if err != nil {
		return OfflinePlan{}, err
	}
	if err := plan.checkSpace(parent, opts.CacheDir); err != nil {
		return OfflinePlan{}, err
	}
	return plan, nil
}

func (p OfflinePlan) checkSpace(parent, cache string) error {
	bundle := p.FirmwareBytes + p.PrivateDiskBytes
	if p.SameVolume {
		return host.RequireDiskBytes(parent, max(p.CachePeakBytes, p.CacheGrowthBytes+bundle))
	}
	if err := host.RequireDiskBytes(cache, p.CachePeakBytes); err != nil {
		return err
	}
	return host.RequireDiskBytes(parent, bundle)
}

// PrepareOffline caches only the selected files and publishes a new bundle.
// The IPSW's wrapped OS image is never used as a raw disk. An interrupted
// preparation reuses verified cache entries and private partial downloads.
func (r *IPSW) PrepareOffline(ctx context.Context, spec vm.Spec, code string, opts OfflineOptions) (OfflinePlan, error) {
	plan, err := r.PlanOffline(ctx, spec, opts)
	if err != nil {
		return OfflinePlan{}, err
	}
	if !filepath.IsAbs(code) || filepath.Clean(code) != code {
		return OfflinePlan{}, errors.New("UEFI CODE 需要规范绝对路径")
	}
	digest, err := flashDigest(ctx, code)
	if err != nil {
		return OfflinePlan{}, err
	}
	for _, p := range plan.Payloads {
		if _, err := r.ExtractResumable(ctx, p.Component, filepath.Join(opts.CacheDir, p.CacheName()), ""); err != nil {
			return OfflinePlan{}, fmt.Errorf("%s: %w", p.Component, err)
		}
	}
	if err := host.RequireDiskBytes(filepath.Dir(spec.Directory), plan.FirmwareBytes+plan.PrivateDiskBytes); err != nil {
		return OfflinePlan{}, err
	}
	err = stageBundle(ctx, spec, code, plan.shared, func(stage string) error {
		if err := r.unchanged(); err != nil {
			return err
		}
		return (Plan{CodeSHA256: digest}).verifyCode(ctx, stage)
	})
	if err != nil {
		return OfflinePlan{}, err
	}
	return plan, nil
}
