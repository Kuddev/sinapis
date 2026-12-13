package runtimeui

import (
	"context"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

func (b *Backend) DisplayBackend() uiapi.DisplayBackend {
	options, _, _, _ := b.config()
	backend, _ := b.controller(options).(uiapi.DisplayBackend)
	return backend
}

func (b *Backend) OpenDisplay(ctx context.Context, r uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	backend := b.DisplayBackend()
	if backend == nil {
		return nil, ErrUnsupported
	}
	return backend.OpenDisplay(ctx, r)
}
