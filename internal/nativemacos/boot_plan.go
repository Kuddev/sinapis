package nativemacos

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/agentproto"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

// BundleInputs describes a matching UEFI boot disk and restore source.
// The OS entry in UniversalMac is wrapped and is never a raw disk.
type BundleInputs struct {
	Schema            int    `json:"schema"`
	IPSW              string `json:"ipsw"`
	Build             string `json:"build"`
	CacheDir          string `json:"cache_dir"`
	SharedBaseDir     string `json:"shared_base_dir"`
	InitialWriteBytes int64  `json:"initial_write_bytes"`
}

func bundleInputs(path string) (BundleInputs, error) {
	var in BundleInputs
	f, st, err := openRegular(path)
	if err != nil {
		return in, err
	}
	defer f.Close()
	if st.Size() > 64<<10 {
		return in, errors.New("macOS 输入文件过大")
	}
	dec := json.NewDecoder(io.LimitReader(f, 65537))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return in, err
	}
	if dec.Decode(new(any)) != io.EOF || in.Schema != 1 || in.Build == "" || len(in.Build) > 32 || in.InitialWriteBytes < 0 {
		return in, errors.New("需要 schema 1、明确的 macOS 构建号与非负增量写入预算")
	}
	for _, dir := range []string{in.CacheDir, in.SharedBaseDir} {
		if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
			return in, errors.New("需要引导缓存和只读基盘的规范绝对目录")
		}
	}
	if !filepath.IsAbs(in.IPSW) {
		u, err := url.Parse(in.IPSW)
		if err != nil || !appleRestoreURL(u) || !strings.HasSuffix(strings.ToLower(u.Path), ".ipsw") {
			return in, errors.New("IPSW 需要本地绝对路径或 Apple CDN 的公开 HTTPS 地址")
		}
	}
	return in, nil
}

func appleRestoreURL(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "updates.cdn-apple.com", "updates-http.cdn-apple.com", "secure-appldnld.apple.com", "appldnld.apple.com":
		return true
	}
	return false
}

func (d Driver) openRestore(ctx context.Context, in BundleInputs, model string) (*IPSW, error) {
	if filepath.IsAbs(in.IPSW) {
		return OpenLocalIPSW(ctx, in.IPSW, model, "Erase")
	}
	client := &http.Client{Transport: d.transport, Timeout: 30 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 4 || !appleRestoreURL(req.URL) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	return OpenRemoteIPSW(ctx, client, in.IPSW, model, "Erase")
}

type bootArtifact struct {
	Payload
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}
type bootManifest struct {
	Profile      string               `json:"profile"`
	Product      string               `json:"product"`
	Version      string               `json:"version"`
	Build        string               `json:"build"`
	Agent        agentproto.Bootstrap `json:"agent"`
	Code         string               `json:"code"`
	CodeSHA256   string               `json:"code_sha256"`
	Vars         string               `json:"vars"`
	Disk         string               `json:"disk"`
	Base         vm.DiskBase          `json:"base"`
	BaseSize     int64                `json:"base_bytes"`
	BaseModified int64                `json:"base_modified_ns"`
	RootFS       Image                `json:"rootfs"`
	Files        []bootArtifact       `json:"files"`
}
type macReceipt struct {
	Boot    bootManifest `json:"boot"`
	Binding string       `json:"binding"`
}

// Bind every relative payload name and digest to this task and the local
// descriptor. Keep absolute host paths and download URLs out of the bundle.
func (b bootManifest) binding(id string, in BundleInputs, p Plan) string {
	data, _ := json.Marshal([]any{id, in, p.Spec, p.CodeSHA256, b})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func inspectBundle(ctx context.Context, r uiapi.Request) (Plan, BundleInputs, error) {
	in, err := bundleInputs(r.Path)
	if err != nil {
		return Plan{}, in, err
	}
	p, err := inspectRuntime(ctx, r)
	if err != nil {
		return Plan{}, in, err
	}
	manifest, err := engine.ReadManifest(p.Spec.Runtime)
	if err != nil || !manifest.Capabilities.Graphics || !manifest.Capabilities.FrameBus {
		return Plan{}, in, errors.New("macOS 设备运行时必须支持 graphics 和 frames_shm")
	}
	p.Spec.Build = in.Build
	p.Recipe = provision.MacBundleRecipe()
	return p, in, nil
}

func (d Driver) planBundle(ctx context.Context, r uiapi.Request, prepare func(Plan, BundleInputs, *IPSW) error) (Plan, BundleInputs, error) {
	p, in, err := inspectBundle(ctx, r)
	if err != nil {
		return Plan{}, in, err
	}
	archive, err := d.openRestore(ctx, in, p.Spec.Model)
	if err != nil {
		return Plan{}, in, err
	}
	defer archive.Close()
	plan, err := archive.PlanOffline(ctx, p.Spec, OfflineOptions{CacheDir: in.CacheDir, SharedBaseDir: in.SharedBaseDir, InitialWriteBytes: in.InitialWriteBytes})
	if err != nil {
		return Plan{}, in, err
	}
	if !plan.SameVolume {
		return Plan{}, in, errors.New("只读引导载荷缓存与设备须同卷，以便共享文件")
	}
	p.Offline = &plan
	p.RequiredBytes = max(plan.CachePeakBytes, plan.CacheGrowthBytes+plan.FirmwareBytes+plan.PrivateDiskBytes)
	if prepare != nil {
		err = prepare(p, in, archive)
	}
	return p, in, err
}

func (d Driver) PrepareMac(ctx context.Context, r provision.Record, emit func(uiapi.Step)) ([]byte, error) {
	if r.Task.ID == "" || d.Registry == nil || !provision.MacBundle(r.Request) {
		return nil, errors.New("缺少 macOS 离线置备任务")
	}
	var out macReceipt
	p, in, err := d.planBundle(ctx, r.Request, func(p Plan, in BundleInputs, archive *IPSW) error {
		records, err := d.Registry.List(ctx)
		if err != nil {
			return err
		}
		for _, other := range records {
			if other.CID == p.Spec.CID || other.Name == p.Spec.Name || other.Directory == p.Spec.Directory {
				return errors.New("设备名称、目录或 CID 已被占用")
			}
		}
		base, err := vm.FindDiskBase(in.SharedBaseDir)
		if err != nil {
			return err
		}
		st, err := os.Lstat(filepath.Join(in.SharedBaseDir, base.Name))
		if err != nil {
			return err
		}
		out.Boot = bootManifest{Profile: provision.MacOSARM64, Product: p.Spec.Model, Version: p.Spec.Version, Build: p.Spec.Build,
			Agent: agentproto.VSockBootstrap(p.Spec.CID),
			Code:  vm.ARM64EFIFirmware, CodeSHA256: p.CodeSHA256, Vars: vm.ARM64EFIVars, Disk: "Disk.qcow2", Base: base, BaseSize: st.Size(), BaseModified: st.ModTime().UnixNano(), RootFS: p.Offline.RootFS}
		var total, done int64
		for _, item := range p.Offline.Payloads {
			total += item.Bytes
		}
		for _, item := range p.Offline.Payloads {
			hash, err := archive.ExtractResumable(ctx, item.Component, filepath.Join(in.CacheDir, item.CacheName()), "")
			if err != nil {
				return fmt.Errorf("%s: %w", item.Component, err)
			}
			out.Boot.Files = append(out.Boot.Files, bootArtifact{item, item.CacheName(), hash})
			done += item.Bytes
			if emit != nil {
				emit(uiapi.Step{Detail: fmt.Sprintf("已校验 %s (%s)", item.Component, p.Spec.Build), Bytes: done, Total: total})
			}
		}
		return archive.unchanged()
	})
	if err != nil {
		return nil, err
	}
	out.Binding = out.Boot.binding(r.Task.ID, in, p)
	return json.Marshal(out)
}
