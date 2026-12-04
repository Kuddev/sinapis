package service

import (
	"context"
	"encoding/json"

	"github.com/Kuddev/sinapis/internal/store"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/recipes"
)

func (s *Service) catalog(ctx context.Context, r uiapi.Request) (uiapi.Event, error) {
	var result any
	if r.Action == "recipe.list" {
		entries, err := recipes.List()
		if err != nil {
			return uiapi.Event{}, err
		}
		result = entries
	} else {
		dir := r.CacheDir
		if dir == "" {
			settings, err := s.loadSettings()
			if err != nil {
				return uiapi.Event{}, err
			}
			dir, err = store.DataRoot(settings.DataDir)
			if err != nil {
				return uiapi.Event{}, err
			}
		}
		cache, err := store.New(dir, "")
		if err != nil {
			return uiapi.Event{}, err
		}
		defer cache.Close()
		if r.Action == "cache.remove" {
			if err = cache.Remove(r.ID); err != nil {
				return uiapi.Event{}, err
			}
			result = map[string]string{"removed": r.ID}
		} else {
			result, err = cache.List()
			if err != nil {
				return uiapi.Event{}, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return uiapi.Event{}, err
	}
	data, err := json.Marshal(result)
	return uiapi.Event{ResultJSON: data, Stage: "查询完成"}, err
}
