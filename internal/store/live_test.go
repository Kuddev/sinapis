package store_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/Kuddev/sinapis/internal/store"
	"github.com/Kuddev/sinapis/recipes"
)

// Opt-in test against the exact pinned upstream release; never part of offline CI.
func TestLiveUpstreamResume(t *testing.T) {
	if os.Getenv("SINAPIS_LIVE_DOWNLOAD") != "1" {
		t.Skip("opt in with SINAPIS_LIVE_DOWNLOAD=1")
	}
	recipe, err := recipes.Get("ios-vphone-macos")
	if err != nil {
		t.Fatal(err)
	}
	cache, err := store.New(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	ctx, cancel := context.WithCancel(context.Background())
	_, err = cache.Fetch(ctx, recipe.Artifacts[0], func(p store.Progress) {
		if p.Stage == "download" && p.Bytes >= 1<<20 {
			cancel()
		}
	})
	cancel()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("first download did not cancel: %v", err)
	}
	result, err := cache.Fetch(context.Background(), recipe.Artifacts[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.ResumedFrom <= 0 {
		t.Fatal("upstream did not resume retained bytes")
	}
	t.Logf("upstream resume verified: bytes=%d resumed_from=%d sha256=%s", result.Bytes, result.ResumedFrom, result.SHA256)
}
