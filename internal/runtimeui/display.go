package runtimeui

import (
	"context"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func (b *Backend) OpenDisplay(ctx context.Context, r uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	options, _, _, _ := b.config()
	backend, ok := b.controller(options).(uiapi.DisplayBackend)
	if !ok {
		return nil, ErrUnsupported
	}
	return backend.OpenDisplay(ctx, r)
}
