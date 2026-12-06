package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/catalog"
)

func TestLiveParallelAppleCancellationAndResume(t *testing.T) {
	if os.Getenv("SINAPIS_LIVE_PARALLEL") != "1" {
		t.Skip("opt in with SINAPIS_LIVE_PARALLEL=1")
	}
	versions, err := catalog.Bundled("ios", "windows", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	c := parallelCache(t, 256<<10)
	path := filepath.Join(t.TempDir(), "iphone.ipsw")
	var prefix int64
	for attempt := 0; attempt < 2; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		_, err = c.DownloadSource(ctx, versions[0].URL, path, func(p Progress) {
			if p.Bytes >= prefix+3<<20 {
				cancel()
			}
		})
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		info, err := os.Stat(path + ".part")
		if err != nil || info.Size() <= prefix {
			t.Fatal("contiguous download prefix did not grow", info, err)
		}
		t.Logf("attempt=%d connections=4 resumed_prefix=%d retained_prefix=%d", attempt+1, prefix, info.Size())
		prefix = info.Size()
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cancelled firmware published", err)
	}
}
