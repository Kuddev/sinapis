package vm

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Keep the marker beside the writable disks so a second library sees the same
// interrupted run. Only the holder of .sinapis-owner.lock may change it.
const runMarker = ".sinapis-run.json"

type runLayout struct {
	Version int            `json:"version"`
	Profile GuestProfileID `json:"profile"`
	Base    DiskBase       `json:"base"`
	Overlay bool           `json:"overlay"`
	Aux     bool           `json:"aux"`
	SEP     bool           `json:"sep"`
	Vars    string         `json:"vars,omitempty"`
	NVRAM   int64          `json:"nvram_bytes,omitempty"`
	SEPRaw  int64          `json:"sep_bytes,omitempty"`
}

func nativeLayout(spec Spec) (runLayout, error) {
	dir := spec.Directory
	base, err := FindDiskBase(dir)
	if err != nil {
		return runLayout{}, err
	}
	r := runLayout{Version: 1, Profile: spec.NativeGuestID(), Base: base}
	if err := regularCloneFile(filepath.Join(dir, overlayName)); err == nil {
		r.Overlay = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return r, err
	}
	switch r.Profile {
	case MacOSARM64:
		_, r.Vars, err = openFlash(filepath.Join(dir, ARM64EFIVars), os.O_RDONLY)
		return r, err
	case IOSARM64:
		for _, name := range []string{"nvram.bin", "SEPStorage", IOSAuxImage, IOSSEPImage} {
			path := filepath.Join(dir, name)
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) && name != "nvram.bin" {
				continue
			}
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
				return r, fmt.Errorf("无效的 iOS 存储文件 %s", name)
			}
			if err := CheckPrivateDisk(path); err != nil {
				return r, fmt.Errorf("%s 必须独立存放：%w", name, err)
			}
			switch name {
			case "nvram.bin":
				r.NVRAM = info.Size()
			case "SEPStorage":
				r.SEPRaw = info.Size()
			case IOSAuxImage:
				r.Aux = true
			case IOSSEPImage:
				r.SEP = true
			}
		}
		return r, nil
	default:
		return r, errors.New("无法识别原生设备的磁盘布局")
	}
}

// MarkNativeRun publishes the complete layout before the child can write.
// A checked restart also excludes all existing warm generations from future
// automatic selection, even after the subsequent clean shutdown.
func MarkNativeRun(spec Spec, interrupted bool) error {
	layout, err := nativeLayout(spec)
	if err != nil {
		return err
	}
	if interrupted && layout.Overlay {
		if err := excludeInterruptedSlots(spec.Directory, layout.Profile); err != nil {
			return err
		}
	}
	data, err := json.Marshal(layout)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(spec.Directory, runMarker), data)
}

// FinishNativeRun runs after a clean engine exit or a completed cold restore,
// before releasing ownership. An interrupted cleanup only costs another check.
func FinishNativeRun(dir string) error {
	path := filepath.Join(dir, runMarker)
	if err := regularCloneFile(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncDirectory(dir)
}

// Cold snapshots can create a new overlay and compaction can replace it.
// Keep the interrupted generation intact until a checked boot or cold restore.
func requireCleanExit(dir string) error {
	_, err := os.Lstat(filepath.Join(dir, runMarker))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("上次运行中断，请先启动设备完成磁盘检查并正常关机，或恢复已知完好的冷快照")
}

// CheckInterruptedRun runs before any disk conversion or warm slot selection.
// A successful check preserves the marker until a clean exit. Raw disks have
// no container metadata to check. Guest filesystem recovery needs a cold boot.
func CheckInterruptedRun(ctx context.Context, spec Spec) (bool, error) {
	data, err := regularRead(filepath.Join(spec.Directory, runMarker), 4096)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	var prior runLayout
	if err := json.Unmarshal(data, &prior); err != nil || prior.Version != 1 {
		return true, errors.New("上次运行的磁盘记录损坏或版本不受支持")
	}
	layout, err := nativeLayout(spec)
	if err != nil {
		return true, err
	}
	if layout != prior {
		return true, errors.New("上次运行后磁盘布局或容量发生变化，请核对写层及伴生盘")
	}
	return true, layout.check(ctx, spec)
}

func (r runLayout) check(ctx context.Context, spec Spec) error {
	dir := spec.Directory
	var images []string
	if r.Overlay {
		if err := CheckDiskOverlay(dir, r.Base); err != nil {
			return err
		}
		if err := checkInterruptedRoot(filepath.Join(dir, overlayName), r.Base.VirtualBytes); err != nil {
			return fmt.Errorf("%s 头部检查失败：%w", overlayName, err)
		}
		images = append(images, overlayName)
	} else if err := CheckRawLayout(dir); err != nil {
		return err
	} else if err := CheckPrivateDisk(filepath.Join(dir, r.Base.Name)); err != nil {
		return err
	}
	if r.Aux || r.SEP {
		sep, ready, err := IOSLiveStorageReady(dir)
		if err != nil {
			return err
		}
		if !ready || sep != r.SEP {
			return errors.New("iOS 快照伴生盘不完整")
		}
		images = append(images, IOSAuxImage)
		if sep {
			images = append(images, IOSSEPImage)
		}
	}
	if r.Vars == "qcow2" {
		images = append(images, ARM64EFIVars)
	}
	if len(images) == 0 {
		return ctx.Err()
	}
	tool, err := FindQEMUImg(spec.Runtime, "", runtime.GOOS)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	for _, image := range images {
		// Never pass -r, -U or a path supplied by the marker. Every nonzero
		// status (including leaked clusters) requires operator attention.
		if _, err := imageCommand(ctx, dir, tool, "check", "-q", "-f", "qcow2", image); err != nil {
			return fmt.Errorf("%s 只读检查失败：%w", image, err)
		}
	}
	return ctx.Err()
}

// qemu-img check may report success even with the dirty or corrupt bit set.
// CheckDiskOverlay already validates shared parents, but a private raw base
// may have a legacy leaf without the standard relative backing extension.
func checkInterruptedRoot(path string, size int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var h [104]byte
	if _, err := io.ReadFull(f, h[:]); err != nil {
		return err
	}
	be := binary.BigEndian
	version := be.Uint32(h[4:])
	if string(h[:4]) != "QFI\xfb" || (version != 2 && version != 3) || size <= 0 || be.Uint64(h[24:]) != uint64(size) {
		return errors.New("qcow2 格式或虚拟容量异常")
	}
	if version == 3 && be.Uint64(h[72:])&^uint64(1<<3) != 0 {
		return errors.New("qcow2 标记为未清理、损坏或含不支持的特性")
	}
	return nil
}
