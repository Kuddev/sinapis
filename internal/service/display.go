package service

import (
	"context"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

// ResolveDisplayBackend selects one controller for admission and binding.
func (s *Service) ResolveDisplayBackend(ctx context.Context) (uiapi.DisplayBackend, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	settings, err := s.loadSettings()
	if err != nil {
		return nil, err
	}
	s.configureRuntime(settings)
	if source, ok := s.Runtime.(interface{ DisplayBackend() uiapi.DisplayBackend }); ok {
		return source.DisplayBackend(), nil
	}
	backend, _ := s.Runtime.(uiapi.DisplayBackend)
	return backend, nil
}

func (s *Service) OpenDisplay(ctx context.Context, r uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	backend, err := s.ResolveDisplayBackend(ctx)
	if err != nil {
		return nil, err
	}
	if backend == nil {
		return nil, ErrUnsupported
	}
	return backend.OpenDisplay(ctx, r)
}
