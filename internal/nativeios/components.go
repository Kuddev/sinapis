package nativeios

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/nativecomponents"
	"github.com/Kuddev/sinapis/internal/store"
)

func (d Driver) installWindowsComponents(ctx context.Context, work string, p Inputs, progress func(string, int64, int64)) (Inputs, error) {
	var packages []nativecomponents.Package
	plan := filepath.Join(work, "host-components.json")
	if err := readJSON(plan, &packages); errors.Is(err, os.ErrNotExist) {
		packages = nativecomponents.WindowsPackages()
		if err = writeJSON(plan, packages); err != nil {
			return p, err
		}
	} else if err != nil {
		return p, err
	}
	install := d.InstallComponents
	if install == nil {
		cache, err := d.downloadCache()
		if err != nil {
			return p, err
		}
		defer cache.Close()
		installer := nativecomponents.Installer{Root: filepath.Join(d.Root, "engines", "components"), Cache: cache}
		install = func(ctx context.Context, emit func(store.Progress)) (nativecomponents.WindowsBase, error) {
			return installer.EnsureWindowsBase(ctx, packages, emit)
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
	p.Runtime, p.RestoreHelper, p.OpenAVB, p.OpenSEP = paths.Runtime, paths.RestoreHelper, paths.OpenAVB, paths.OpenSEP
	if err = p.validate(); err != nil {
		return p, err
	}
	if err = writeJSON(filepath.Join(work, "inputs.json"), p); err != nil {
		return p, err
	}
	return p, nil
}
