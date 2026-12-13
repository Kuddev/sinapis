package iosbuild

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/filelock"
)

const (
	baseDisplayWidth  = 393
	baseDisplayHeight = 852
)

// DisplayScaleUpdate describes the persisted display-scale state of a stopped bundle.
type DisplayScaleUpdate struct {
	Directory    string `json:"directory"`
	Scale        int    `json:"scale"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	NVRAMChanged bool   `json:"nvram_changed"`
	ResChanged   bool   `json:"res_changed"`
	MetaChanged  bool   `json:"meta_changed"`
}

// ConfigureBundleDisplayScale updates a stopped iOS bundle's LLB NVRAM scale,
// gfx-res dimensions, and bundle metadata together under the VM owner lock.
func ConfigureBundleDisplayScale(directory string, scale int) (DisplayScaleUpdate, error) {
	if scale < 1 || scale > 3 {
		return DisplayScaleUpdate{}, fmt.Errorf("display scale must be 1, 2 or 3: %d", scale)
	}
	if !filepath.IsAbs(directory) {
		return DisplayScaleUpdate{}, errors.New("bundle directory must be an absolute path")
	}
	lock, err := filelock.Acquire(filepath.Join(directory, ".sinapis-owner.lock"))
	if err != nil {
		return DisplayScaleUpdate{}, fmt.Errorf("无法获取设备目录锁（请先停止虚拟机）：%w", err)
	}
	defer lock.Close()
	return ConfigureOwnedDisplayScale(directory, scale)
}

// ConfigureOwnedDisplayScale requires the caller to hold .sinapis-owner.lock.
func ConfigureOwnedDisplayScale(directory string, scale int) (DisplayScaleUpdate, error) {
	nvramPath := filepath.Join(directory, "nvram.bin")
	nvram, err := os.ReadFile(nvramPath)
	if err != nil {
		return DisplayScaleUpdate{}, fmt.Errorf("读取 nvram.bin 失败：%w", err)
	}
	updatedNVRAM, nvramChanged, err := ConfigureDisplayScaleNVRAM(nvram, scale)
	if err != nil {
		return DisplayScaleUpdate{}, err
	}

	width, height := baseDisplayWidth*scale, baseDisplayHeight*scale
	wantRes := []byte(fmt.Sprintf("%dx%d\n", width, height))
	resPath := filepath.Join(directory, "gfx-res")
	oldRes, _ := os.ReadFile(resPath)
	resChanged := !bytes.Equal(oldRes, wantRes)

	metaPath := filepath.Join(directory, "sinapis-bundle.json")
	var updatedMeta []byte
	metaChanged := false
	if rawMeta, err := os.ReadFile(metaPath); err == nil {
		var bundle Bundle
		if err := json.Unmarshal(rawMeta, &bundle); err != nil {
			return DisplayScaleUpdate{}, fmt.Errorf("解析 sinapis-bundle.json 失败：%w", err)
		}
		if bundle.Scale != scale {
			bundle.Scale = scale
			updatedMeta, err = json.Marshal(bundle)
			if err != nil {
				return DisplayScaleUpdate{}, err
			}
			metaChanged = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return DisplayScaleUpdate{}, fmt.Errorf("读取 sinapis-bundle.json 失败：%w", err)
	}

	if nvramChanged {
		if err := atomicReplaceFile(nvramPath, updatedNVRAM); err != nil {
			return DisplayScaleUpdate{}, fmt.Errorf("写入 nvram.bin 失败：%w", err)
		}
		// Drop any derived snapshot aux-pci.qcow2 so the next live-snapshot
		// preparation re-imports the updated NVRAM sectors cleanly.
		if err := os.Remove(filepath.Join(directory, "aux-pci.qcow2")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return DisplayScaleUpdate{}, fmt.Errorf("清理过期 aux-pci.qcow2 失败：%w", err)
		}
	}
	if resChanged {
		if err := atomicReplaceFile(resPath, wantRes); err != nil {
			return DisplayScaleUpdate{}, fmt.Errorf("写入 gfx-res 失败：%w", err)
		}
	}
	if metaChanged {
		if err := atomicReplaceFile(metaPath, updatedMeta); err != nil {
			return DisplayScaleUpdate{}, fmt.Errorf("写入 sinapis-bundle.json 失败：%w", err)
		}
	}

	return DisplayScaleUpdate{
		Directory:    directory,
		Scale:        scale,
		Width:        width,
		Height:       height,
		NVRAMChanged: nvramChanged,
		ResChanged:   resChanged,
		MetaChanged:  metaChanged,
	}, nil
}

func atomicReplaceFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".sinapis-scale-*")
	if err != nil {
		return err
	}
	temp := f.Name()
	defer os.Remove(temp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return os.Rename(temp, path)
}

// ConfigureDisplayScaleNVRAM sets LLB's /chosen/display-scale for iOS 26.
// The caller must publish the result while holding the stopped VM's owner lock.
// The instruction sequence follows vphone-linux's pinned tools/display-scale.py.
func ConfigureDisplayScaleNVRAM(source []byte, scale int) ([]byte, bool, error) {
	if scale < 1 || scale > 3 {
		return nil, false, fmt.Errorf("display scale must be 1, 2 or 3: %d", scale)
	}
	if len(source) < 12 || len(source) > 64<<20 {
		return nil, false, fmt.Errorf("invalid NVRAM storage size: %d", len(source))
	}
	offset, register, original := -1, uint32(0), uint32(0)
	for at := 0; at+12 <= len(source); at += 4 {
		first := binary.LittleEndian.Uint32(source[at:])
		if first&0xfffffc00 != 0x53105c00 { // ubfx wD, wS, #16, #8
			continue
		}
		rd := first & 31
		add := uint32(0x11000400) | rd<<5 | rd // add wD, wD, #1
		second := binary.LittleEndian.Uint32(source[at+4:])
		third := binary.LittleEndian.Uint32(source[at+8:])
		mov := second&0xffe0001f == 0x52800000|rd
		store := third&0xffc0001f == 0xb9000000|rd || third&0xffe00c1f == 0xb8000000|rd
		if !store || second != add && !mov {
			continue
		}
		if offset >= 0 {
			return nil, false, fmt.Errorf("multiple LLB display-scale computations at %#x and %#x", offset, at+4)
		}
		offset, register, original = at+4, rd, add
	}
	if offset < 0 {
		return nil, false, fmt.Errorf("LLB display-scale computation not found")
	}
	word := original // The boot video scale is 3x.
	if scale != 3 {
		word = 0x52800000 | uint32(scale)<<5 | register // mov wD, #scale
	}
	out := bytes.Clone(source)
	changed := binary.LittleEndian.Uint32(out[offset:]) != word
	binary.LittleEndian.PutUint32(out[offset:], word)
	return out, changed, nil
}
