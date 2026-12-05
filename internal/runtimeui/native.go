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
	options, cache, proxy, _ := d.backend.config()
	return (nativeios.Driver{Root: options.DataDir, CacheDir: cache, Proxy: proxy}).RunStep(ctx, r, step, emit)
}
