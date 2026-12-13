package runtimeui

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/nativeios"
	"github.com/Kuddev/sinapis/internal/nativemacos"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

// EnableNativeProvisioning binds task execution to the current data/cache
// settings. The daemon calls this once before accepting client requests.
func (b *Backend) EnableNativeProvisioning() { b.Provisioner = nativeProvisioner{b} }

type nativeProvisioner struct{ backend *Backend }

func (d nativeProvisioner) RunStep(ctx context.Context, r provision.Record, step string, emit func(uiapi.Step)) error {
	return d.driver().RunStep(ctx, r, step, emit)
}

// Bind the registry once so a settings change during CODE copying cannot
// redirect registration to a different data directory.
func (b *Backend) taskDriver(store provision.Store, system string) (provision.Driver, error) {
	if system != provision.MacOSARM64 {
		return b.Provisioner, nil
	}
	if _, native := b.Provisioner.(nativeProvisioner); !native {
		if _, ok := b.Provisioner.(provision.Registrar); !ok {
			return nil, ErrUnsupported
		}
		return b.Provisioner, nil
	}
	options, _, _, _ := b.config()
	if options.WSLDistro != "" {
		return nil, errors.New("macos-arm64 需要本机原生引擎")
	}
	options.DataDir = filepath.Dir(store.Root)
	return nativemacos.Driver{Registry: b.controller(options)}, nil
}

func (d nativeProvisioner) BindInputs(ctx context.Context, r provision.Record, path string) error {
	if r.Request.System == provision.MacOSARM64 {
		return errors.New("macos-arm64 不支持绑定 iOS 安装输入")
	}
	return d.driver().BindInstall(ctx, r, path)
}

func (d nativeProvisioner) driver() nativeios.Driver {
	options, cache, proxy, _ := d.backend.config()
	driver := nativeios.Driver{Root: options.DataDir, CacheDir: cache, Proxy: proxy}
	network := d.backend.downloadOptions()
	driver.DownloadOptions = &network
	if controller, ok := d.backend.controller(options).(nativeios.BootController); ok {
		driver.Controller = controller
	}
	return driver
}
