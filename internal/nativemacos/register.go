package nativemacos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/vm"
)

const bootFile = vm.BootManifestFile

type preparedRegistry interface {
	CreatePrepared(context.Context, vm.Spec, vm.PublishBundle) (vm.Spec, error)
}

// After the cache checkpoint no IPSW or network access is needed, including
// a retry after the daemon committed the VM but before the task was saved.
func (d Driver) registerBundle(ctx context.Context, r provision.Record) (string, error) {
	p, in, err := inspectBundle(ctx, r.Request)
	if err != nil {
		return "", err
	}
	var m macReceipt
	if err := json.Unmarshal(r.MacReceipt, &m); err != nil || m.Boot.Agent.ValidateVSock(p.Spec.CID) != nil || m.Binding != m.Boot.binding(r.Task.ID, in, p) || len(m.Boot.Files) == 0 {
		return "", errors.New("macOS 引导回执与任务、固件或输入不匹配")
	}
	s := p.Spec
	if st, err := os.Lstat(s.Directory); err == nil {
		if !st.IsDir() {
			return "", errors.New("设备目录无效")
		}
		if err := m.verifyPublished(ctx, p, in); err != nil {
			return "", err
		}
		return d.registerVerified(ctx, s)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	reg, ok := d.Registry.(preparedRegistry)
	if !ok {
		return "", errors.New("daemon 未提供原子设备登记")
	}
	shared, err := vm.PlanSharedDisk(ctx, in.SharedBaseDir, filepath.Dir(s.Directory), s.Runtime, int64(s.DiskGiB)<<30, in.InitialWriteBytes)
	if err != nil {
		return "", err
	}
	seal := func(stage string) error {
		if err := m.checkBase(stage, in); err != nil {
			return err
		}
		if err := p.verifyCode(ctx, stage); err != nil {
			return err
		}
		staged := s
		staged.Directory = stage
		if err := engine.PrepareDesktopStorage(ctx, staged); err != nil {
			return err
		}
		if err := m.Boot.payloads(ctx, in.CacheDir, stage); err != nil {
			return err
		}
		data, err := json.Marshal(m.Boot)
		if err != nil {
			return err
		}
		if err := writeReceipt(filepath.Join(stage, bootFile), data); err != nil {
			return err
		}
		return writeReceipt(filepath.Join(stage, receipt), []byte(m.Binding))
	}
	var id string
	publish := func(stage, dir string) error {
		original, err := os.Lstat(stage)
		if err != nil {
			return err
		}
		registered, err := reg.CreatePrepared(ctx, s, func() (func() error, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := publishBundle(stage, dir); err != nil {
				return nil, err
			}
			return func() error {
				now, err := os.Lstat(dir)
				if err != nil || !os.SameFile(original, now) {
					return errors.New("设备已被替换，停止回滚")
				}
				return publishBundle(dir, stage)
			}, nil
		})
		id = registered.ID
		return err
	}
	err = stageAndPublish(ctx, s, filepath.Join(s.Runtime, vm.ARM64EFIFirmware), shared, seal, publish)
	return id, err
}

func writeReceipt(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func (m macReceipt) checkBase(dir string, in BundleInputs) error {
	base, err := vm.FindDiskBase(dir)
	if err != nil {
		return err
	}
	if base != m.Boot.Base {
		return errors.New("设备基盘与引导回执不符")
	}
	local, err := os.Lstat(filepath.Join(dir, base.Name))
	if err != nil {
		return err
	}
	original, err := os.Lstat(filepath.Join(in.SharedBaseDir, base.Name))
	if err != nil || !os.SameFile(local, original) || local.Mode().Perm()&0222 != 0 || local.Size() != m.Boot.BaseSize || local.ModTime().UnixNano() != m.Boot.BaseModified {
		return errors.New("只读基盘在置备后已变化")
	}
	if _, err := os.Lstat(filepath.Join(dir, vm.CloneBase)); !errors.Is(err, os.ErrNotExist) {
		return errors.New("设备含额外写层")
	}
	return vm.CheckDiskOverlay(dir, base)
}

func (b bootManifest) payloads(ctx context.Context, src, stage string) error {
	for _, item := range b.Files {
		if item.File != item.CacheName() || len(item.SHA256) != 64 || item.Component == SystemImage {
			return errors.New("无效的引导载荷索引")
		}
		path := filepath.Join(src, item.File)
		f, st, err := openRegular(path)
		if err != nil {
			return err
		}
		if st.Size() != item.Bytes || stage == "" && st.Mode().Perm()&0222 != 0 {
			f.Close()
			return fmt.Errorf("%s 载荷长度或只读权限不符", item.Component)
		}
		_, err = (&IPSW{}).verifyStream(ctx, item.Image, f, io.Discard, item.SHA256)
		f.Close()
		if err != nil {
			return fmt.Errorf("%s 引导载荷校验失败: %w", item.Component, err)
		}
		if stage != "" {
			if err := vm.LinkBootPayload(stage, path, st); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m macReceipt) verifyPublished(ctx context.Context, p Plan, in BundleInputs) error {
	dir := p.Spec.Directory
	manifest, err := json.Marshal(m.Boot)
	if err != nil {
		return err
	}
	for name, want := range map[string][]byte{bootFile: manifest, receipt: []byte(m.Binding)} {
		f, _, err := openRegular(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(f, int64(len(want)+1)))
		f.Close()
		if err != nil || !bytes.Equal(data, want) {
			return errors.New("已发布的 macOS 设备不属于该置备任务或引导回执已变化")
		}
	}
	if err := m.checkBase(dir, in); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(dir, vm.ARM64EFIVars)); err != nil {
		return err
	}
	if err := engine.Validate(p.Spec); err != nil {
		return err
	}
	if err := p.verifyCode(ctx, dir); err != nil {
		return err
	}
	return m.Boot.payloads(ctx, dir, "")
}
