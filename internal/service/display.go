package service

import (
	"context"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func (s *Service) OpenDisplay(ctx context.Context, r uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	settings, err := s.loadSettings()
	if err != nil {
		return nil, err
	}
	s.configureRuntime(settings)
	backend, ok := s.Runtime.(uiapi.DisplayBackend)
	if !ok {
		return nil, ErrUnsupported
	}
	return backend.OpenDisplay(ctx, r)
}
