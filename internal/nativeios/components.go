package nativeios

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/Kuddev/sinapis/internal/nativecomponents"
	"github.com/Kuddev/sinapis/internal/store"
)

func (d Driver) installHostComponents(ctx context.Context, work string, p Inputs, progress func(string, int64, int64)) (Inputs, error) {
	return d.installForPlatform(ctx, work, p, runtime.GOOS, runtime.GOARCH, progress)
}

func (d Driver) installForPlatform(ctx context.Context, work string, p Inputs, goos, arch string, progress func(string, int64, int64)) (Inputs, error) {
	var packages []nativecomponents.Package
	plan := filepath.Join(work, "host-components.json")
	if err := readJSON(plan, &packages); errors.Is(err, os.ErrNotExist) {
		// Linux portable packages already supply their own runtime. Only
		// bootstrap a missing default runtime, never replace explicit inputs.
		if goos == "linux" && d.InstallComponents == nil {
			if p.Runtime != filepath.Join(d.Root, "engines", "sinapis-ios") || checkEngine(p.Runtime) == nil {
				return p, nil
			}
		}
		packages = nativecomponents.PackagesFor(goos, arch)
		if len(packages) == 0 {
			return p, nil
		}
		if err = writeJSON(plan, packages); err != nil {
			return p, err
		}
	} else if err != nil {
		return p, err
	}
	install := d.InstallComponents
	if install == nil {
		if err := ctx.Err(); err != nil {
			return p, err
		}
		// 已固定的旧组件只包含 QEMU。不能下载后覆盖现有 FastQVM，或把旧程序改名使用。
		var localRuntime string
		for _, pkg := range packages {
			if pkg.ID == "ios-engine" && (slices.Contains(pkg.Required, "qemu-system-aarch64.exe") ||
				slices.Contains(pkg.Required, "qemu-system-aarch64")) {
				if err := checkEngine(p.Runtime); err != nil {
					return p, waiting("当前下载包不包含 FastQVM，请将完整引擎放入 %s 后重试（%v）", p.Runtime, err)
				}
				localRuntime = p.Runtime
			}
		}
		cache, err := d.downloadCache()
		if err != nil {
			return p, err
		}
		defer cache.Close()
		installer := nativecomponents.Installer{Root: filepath.Join(d.Root, "engines", "components"), Cache: cache}
		install = func(ctx context.Context, emit func(store.Progress)) (nativecomponents.Base, error) {
			return installer.EnsureBase(ctx, goos+"-"+arch, localRuntime, packages, emit)
		}
	}
	paths, err := install(ctx, func(update store.Progress) {
		label := "下载运行组件"
		switch update.Stage {
		case "verify":
			label = "校验运行组件"
		case "install":
			label = "安装运行组件"
		case "installed":
			label = "运行组件已安装"
		}
		progress(label+" · "+update.ID, update.Bytes, update.Total)
	})
	if err != nil {
		return p, err
	}
	p.Runtime, p.OpenAVB, p.OpenSEP = paths.Runtime, paths.OpenAVB, paths.OpenSEP
	if paths.RestoreHelper != "" {
		p.RestoreHelper = paths.RestoreHelper
	}
	if err = p.validate(); err != nil {
		return p, err
	}
	if err = writeJSON(filepath.Join(work, "inputs.json"), p); err != nil {
		return p, err
	}
	return p, nil
}
