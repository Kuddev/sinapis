package runtimeui

import (
	"context"

	"github.com/Kuddev/sinapis/internal/nativeios"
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

func (d nativeProvisioner) BindInputs(ctx context.Context, r provision.Record, path string) error {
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
