package iosbuild

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Kuddev/sinapis/internal/framebus"
	"github.com/Kuddev/sinapis/internal/sparse"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"howett.net/plist"
)

const BundleSchema = 2

type BundleOptions struct {
	TaskID                   string
	Directory                string
	Model                    string
	CPUs, MemoryGiB, DiskGiB int
	Scale                    int
	DisplayHz                int
	CID                      uint32
	OpenAVB, OpenSEP         string
}

type Bundle struct {
	TaskID                   string `json:"task_id,omitempty"`
	Directory                string `json:"directory"`
	ECID                     uint64 `json:"ecid"`
	Model                    string `json:"model"`
	CPUs, MemoryGiB, DiskGiB int
	Scale                    int    `json:"scale"`
	DisplayHz                int    `json:"display_hz"`
	CID                      uint32 `json:"cid"`
}

// CreateBundle creates only empty sparse storage and schema-2 configuration.
// It never marks firmware, restore or first boot complete. ROMs must be supplied
// from the user's verified runtime; an existing directory is left untouched.
func CreateBundle(ctx context.Context, o BundleOptions) (Bundle, error) {
	var result Bundle
	if o.DisplayHz == 0 {
		o.DisplayHz = framebus.DefaultFPS
	}
	if o.DisplayHz < 30 || o.DisplayHz > 240 {
		return result, errors.New("显示刷新率必须介于 30 和 240 Hz")
	}
	if o.TaskID != "" {
		if raw, err := hex.DecodeString(o.TaskID); err != nil || len(raw) != 16 {
			return result, errors.New("准备任务 ID 无效")
		}
	}
	if !filepath.IsAbs(o.Directory) || strings.ContainsAny(o.Directory, ",\r\n\x00") {
		return result, errors.New("VM 目录必须为不含逗号或控制字符的绝对路径")
	}
	if o.Model != "iPhone17,3" {
		return result, errors.New("原生准备目前支持 iPhone17,3")
	}
	if o.DiskGiB < uiapi.MinDiskGiB || o.DiskGiB > uiapi.MaxDiskGiB {
		return result, fmt.Errorf("iOS 磁盘容量须为 %d–%d GiB", uiapi.MinDiskGiB, uiapi.MaxDiskGiB)
	}
	if o.CPUs < 1 || o.CPUs > 64 || o.MemoryGiB < 1 || o.MemoryGiB > 128 || o.Scale < 1 || o.Scale > 3 || o.CID < 3 || o.CID == ^uint32(0) {
		return result, errors.New("VM 资源、显示比例或 CID 参数无效")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if _, err := os.Lstat(o.Directory); !errors.Is(err, os.ErrNotExist) {
		return result, errors.New("VM 目录已存在，未覆盖已有内容")
	}
	parent := filepath.Dir(o.Directory)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return result, err
	}
	staging, err := os.MkdirTemp(parent, ".sinapis-ios-bundle-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(staging)
	var random [8]byte
	if _, err = rand.Read(random[:]); err != nil {
		return result, err
	}
	ecid := binary.LittleEndian.Uint64(random[:]) & ((1 << 63) - 1)
	if ecid == 0 {
		ecid = 1
	}
	identity, err := plist.Marshal(map[string]any{"ECID": ecid}, plist.BinaryFormat)
	if err != nil {
		return result, err
	}
	config := map[string]any{
		"schemaVersion": BundleSchema, "platformType": "vresearch101", "cpuCount": o.CPUs, "memorySize": uint64(o.MemoryGiB) << 30,
		"screenConfig": map[string]any{"width": 1179, "height": 2556, "pixelsPerInch": 460, "scale": float64(3)},
		"romImages":    map[string]any{"avpBooter": "OpenAVB.bin", "avpSEPBooter": "OpenSEP.bin"},
		"diskImage":    "Disk.img", "nvramStorage": "nvram.bin", "sepStorage": "SEPStorage",
		"networkConfig": map[string]any{"mode": "nat", "macAddress": ""}, "guestProductType": o.Model, "machineIdentifier": identity,
	}
	data, err := plist.Marshal(config, plist.XMLFormat)
	if err != nil {
		return result, err
	}
	for name, data := range map[string][]byte{
		"config.plist": data, "ecid": []byte(fmt.Sprintf("0x%x\n", ecid)), "cid": []byte(strconv.FormatUint(uint64(o.CID), 10) + "\n"),
		"gfx-res": []byte(fmt.Sprintf("%dx%d\n", 393*o.Scale, 852*o.Scale)), "gfx-res.3x": []byte("1179x2556\n"),
	} {
		if err := os.WriteFile(filepath.Join(staging, name), data, 0600); err != nil {
			return result, err
		}
	}
	for name, size := range map[string]int64{"Disk.img": int64(o.DiskGiB) << 30, "nvram.bin": 33570816, "SEPStorage": 512 << 10} {
		if err := sparse.Create(filepath.Join(staging, name), size); err != nil {
			return result, err
		}
	}
	buf := make([]byte, firmwareChunk)
	for name, source := range map[string]string{"OpenAVB.bin": o.OpenAVB, "OpenSEP.bin": o.OpenSEP} {
		if err := copyROM(ctx, source, filepath.Join(staging, name), buf); err != nil {
			return result, fmt.Errorf("%s：%w", name, err)
		}
	}
	result = Bundle{TaskID: o.TaskID, Directory: o.Directory, ECID: ecid, Model: o.Model, CPUs: o.CPUs, MemoryGiB: o.MemoryGiB, DiskGiB: o.DiskGiB, Scale: o.Scale, DisplayHz: o.DisplayHz, CID: o.CID}
	data, err = json.Marshal(result)
	if err != nil {
		return Bundle{}, err
	}
	if err := os.WriteFile(filepath.Join(staging, "sinapis-bundle.json"), data, 0600); err != nil {
		return Bundle{}, err
	}
	if err := ctx.Err(); err != nil {
		return Bundle{}, err
	}
	// Mkdir claims the final directory without replacing another creator's VM.
	if err := os.Mkdir(o.Directory, 0700); err != nil {
		return Bundle{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(o.Directory)
		}
	}()
	files, err := os.ReadDir(staging)
	if err != nil {
		return Bundle{}, err
	}
	for _, file := range files {
		if err := os.Rename(filepath.Join(staging, file.Name()), filepath.Join(o.Directory, file.Name())); err != nil {
			return Bundle{}, err
		}
	}
	committed = true
	return result, nil
}

func copyROM(ctx context.Context, source, destination string, buf []byte) error {
	if !filepath.IsAbs(source) {
		return errors.New("ROM 必须来自已验证运行时的绝对路径")
	}
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 64<<20 {
		return errors.New("ROM 必须为 1 至 64 MiB 的普通文件")
	}
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = copyFirmware(ctx, out, f, buf)
	if err != nil {
		return err
	}
	return out.Sync()
}

const firmwareChunk = 256 << 10

// Hide File.ReadFrom so CopyBuffer uses the caller's scratch space even
// when the context reader prevents the OS from copying between handles.
func copyFirmware(ctx context.Context, dst io.Writer, src io.Reader, buf []byte) (int64, error) {
	return io.CopyBuffer(struct{ io.Writer }{dst}, &contextReader{ctx: ctx, r: src}, buf)
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

// CreateSparseStorage creates a new empty storage file without replacing an
// existing path. Callers can atomically publish it while holding the VM lock.
func CreateSparseStorage(ctx context.Context, path string, size int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(path) || size <= 0 || size > 2048<<30 {
		return errors.New("sparse storage requires an absolute path and supported size")
	}
	return sparse.Create(path, size)
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
