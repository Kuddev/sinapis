package nativemacos

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

// Registration uses the daemon's library and its existing uniqueness checks.
type Registry interface {
	List(context.Context) ([]vm.Record, error)
	Create(context.Context, vm.Spec) (vm.Spec, error)
}

type Driver struct {
	Registry  Registry
	transport http.RoundTripper
}

type Plan struct {
	Offline       *OfflinePlan             `json:"offline,omitempty"`
	RequiredBytes uint64                   `json:"required_bytes,omitempty"`
	Recipe        provision.Definition     `json:"recipe"`
	Spec          vm.Spec                  `json:"spec"`
	Board         string                   `json:"board"`
	CPU           engine.ARM64AccelProfile `json:"cpu"`
	CodeSHA256    string                   `json:"code_sha256"`
	Installed     bool                     `json:"installed"`
}

func flashDigest(ctx context.Context, path string) (string, error) {
	f, st, err := openRegular(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if st.Size() != vm.ARM64EFIFlashBytes {
		return "", errors.New("UEFI CODE 必须为 64 MiB")
	}
	h := sha256.New()
	for n := st.Size(); n > 0; n -= 1 << 20 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if _, err := io.CopyN(h, f, min(n, 1<<20)); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Preview checks inputs without creating a task or touching a VM.
func Preview(ctx context.Context, r uiapi.Request) (Plan, error) {
	if provision.MacBundle(r) {
		p, _, err := (Driver{}).planBundle(ctx, r, nil)
		return p, err
	}
	p, err := inspectPlan(ctx, r)
	if err != nil {
		return Plan{}, err
	}
	if _, err := os.Lstat(p.Spec.Directory); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return Plan{}, fmt.Errorf("设备目录不可用: %w", err)
	}
	p.RequiredBytes = firmwareBytes
	if err := host.RequireDiskBytes(filepath.Dir(p.Spec.Directory), p.RequiredBytes); err != nil {
		return Plan{}, err
	}
	return p, nil
}

func inspectPlan(ctx context.Context, r uiapi.Request) (Plan, error) {
	p, err := inspectRuntime(ctx, r)
	if err != nil {
		return p, err
	}
	info, err := inspectIPSW(ctx, r.Path, p.Spec.Model, "")
	if err != nil {
		return p, err
	}
	if p.Spec.Version != info.Version {
		return p, fmt.Errorf("macOS %s 与 IPSW 中的 %s 不符", p.Spec.Version, info.Version)
	}
	p.Spec.Build = info.Build
	return p, nil
}

func inspectRuntime(ctx context.Context, r uiapi.Request) (Plan, error) {
	var p Plan
	if err := ctx.Err(); err != nil {
		return p, err
	}
	if err := provision.ValidateMacRequest(r); err != nil {
		return p, err
	}
	s := vm.Spec{System: "macos", Engine: r.Engine, Model: r.Model, Version: r.Version, Directory: r.Directory, Runtime: r.Runtime,
		Name: r.Name, CID: r.GuestCID, CPUs: r.Resources.CPUs, MemoryGiB: r.Resources.MemoryGiB, DiskGiB: r.Resources.DiskGiB, DisplayHz: r.DisplayHz}
	if err := s.Validate(); err != nil {
		return p, err
	}
	parent, err := os.Lstat(filepath.Dir(s.Directory))
	if err != nil {
		return p, err
	}
	if !parent.IsDir() {
		return p, errors.New("设备父目录必须为普通目录")
	}
	profile, err := engine.NativeGuestProfile(s)
	if err != nil {
		return p, err
	}
	exe, err := os.Stat(engine.NativeExecutable(s.Runtime))
	if err != nil {
		return p, err
	}
	if !exe.Mode().IsRegular() {
		return p, errors.New("找不到原生 QEMU 可执行文件")
	}
	digest, err := flashDigest(ctx, filepath.Join(s.Runtime, vm.ARM64EFIFirmware))
	if err != nil {
		return p, err
	}
	return Plan{Recipe: provision.MacRecipe(), Spec: s, Board: profile.Board, CPU: profile.CPU, CodeSHA256: digest}, nil
}

const receipt = ".sinapis-macos-preparation"

// The receipt is published atomically with the new directory. A retry after
// publication can recognize its own output, even before the task was saved.
func (p Plan) stamp(id string) []byte {
	p.RequiredBytes = 0 // Preview estimates must not change a saved task receipt.
	data, _ := json.Marshal(p)
	sum := sha256.Sum256(append(data, id...))
	return []byte(hex.EncodeToString(sum[:]))
}

func (p Plan) verify(ctx context.Context, id string) error {
	dir := p.Spec.Directory
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return errors.New("设备目录无效")
	}
	f, _, err := openRegular(filepath.Join(dir, receipt))
	if err != nil {
		return err
	}
	defer f.Close()
	expected := p.stamp(id)
	data, err := io.ReadAll(io.LimitReader(f, int64(len(expected)+1)))
	if err != nil || !bytes.Equal(data, expected) {
		return errors.New("目录不属于此置备任务或输入已改变")
	}
	for name, size := range map[string]int64{"Disk.img": int64(p.Spec.DiskGiB) << 30, vm.ARM64EFIVars: vm.ARM64EFIFlashBytes} {
		path := filepath.Join(dir, name)
		st, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() || st.Size() != size {
			return fmt.Errorf("置备输出 %s 长度或类型错误", name)
		}
		if err := vm.CheckPrivateDisk(path); err != nil {
			return err
		}
	}
	if err := engine.Validate(p.Spec); err != nil {
		return err
	}
	return p.verifyCode(ctx, dir)
}

func (p Plan) verifyCode(ctx context.Context, dir string) error {
	got, err := flashDigest(ctx, filepath.Join(dir, vm.ARM64EFIFirmware))
	if err != nil {
		return err
	}
	if got != p.CodeSHA256 {
		return errors.New("UEFI CODE 与源文件不一致")
	}
	return nil
}

func (d Driver) RunStep(ctx context.Context, r provision.Record, step string, emit func(uiapi.Step)) error {
	if step != "macos.prepare" || r.Task.ID == "" || d.Registry == nil {
		return errors.New("macos-arm64 置备任务无效")
	}
	p, err := inspectPlan(ctx, r.Request)
	if err != nil {
		return err
	}
	if emit != nil {
		emit(uiapi.Step{Detail: fmt.Sprintf("已核对 %s · macOS %s (%s) · %s", p.Spec.Model, p.Spec.Version, p.Spec.Build, p.Board)})
	}
	if _, err := os.Lstat(p.Spec.Directory); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return p.verify(ctx, r.Task.ID)
	}
	records, err := d.Registry.List(ctx)
	if err != nil {
		return err
	}
	for _, existing := range records {
		if existing.CID == p.Spec.CID || existing.Name == p.Spec.Name || existing.Directory == p.Spec.Directory {
			return errors.New("设备名称、目录或 CID 已被占用")
		}
	}
	return createBundle(ctx, p.Spec, filepath.Join(p.Spec.Runtime, vm.ARM64EFIFirmware), func(stage string) error {
		if err := p.verifyCode(ctx, stage); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(stage, receipt), p.stamp(r.Task.ID), 0600)
	})
}

func (d Driver) Register(ctx context.Context, r provision.Record) (string, error) {
	if d.Registry == nil || r.Task.ID == "" {
		return "", errors.New("缺少 macos-arm64 置备任务或资料库")
	}
	if provision.MacBundle(r.Request) {
		return d.registerBundle(ctx, r)
	}
	p, err := inspectPlan(ctx, r.Request)
	if err != nil {
		return "", err
	}
	if err := p.verify(ctx, r.Task.ID); err != nil {
		return "", err
	}
	return d.registerVerified(ctx, p.Spec)
}

func (d Driver) registerVerified(ctx context.Context, s vm.Spec) (string, error) {
	list, err := d.Registry.List(ctx)
	if err != nil {
		return "", err
	}
	if s.Directory, err = filepath.EvalSymlinks(s.Directory); err != nil {
		return "", err
	}
	if s.Runtime, err = filepath.EvalSymlinks(s.Runtime); err != nil {
		return "", err
	}
	for _, v := range list {
		if v.Directory != s.Directory {
			continue
		}
		if v.Runtime != s.Runtime || v.Name != s.Name || v.CID != s.CID || v.NativeGuestID() != vm.MacOSARM64 || v.Model != s.Model ||
			v.Build != s.Build || v.Version != s.Version || v.DiskGiB != s.DiskGiB || v.CPUs != s.CPUs || v.MemoryGiB != s.MemoryGiB || v.DisplayHz != s.DisplayHz {
			return "", errors.New("已登记的设备与置备配置不符")
		}
		return v.ID, nil
	}
	registered, err := d.Registry.Create(ctx, s)
	return registered.ID, err
}
