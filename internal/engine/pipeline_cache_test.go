package engine

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestRendererCacheIsPrivateAndOptional(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("native renderer hosts")
	}
	root := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", root)
	t.Setenv("LocalAppData", root)
	t.Setenv("SINAPIS_PIPELINE_CACHE_DIR", "")
	spec := nativeFixture(t)
	other := spec
	other.Directory = t.TempDir()
	one, two := pipelineCacheEnv(spec), pipelineCacheEnv(other)
	const key = "SINAPIS_PIPELINE_CACHE_DIR="
	cache := strings.TrimPrefix(one, key)
	if one == two || !filepath.IsAbs(cache) || filepath.Dir(filepath.Dir(filepath.Dir(cache))) != root {
		t.Fatal(one, two)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if path := pipelineCacheEnv(spec); path != one {
				t.Error(path)
			}
		})
	}
	wg.Wait()
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(`{"capabilities":{"graphics":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	launch := func(want string) {
		t.Helper()
		cmd, err := NativeCommand(spec, NativeOptions{SharedMemory: "/proc/self/fd/3"})
		if err != nil || !slices.Contains(cmd.Environ(), want) {
			t.Fatalf("cache %q not selected: %v", want, err)
		}
	}
	if err := os.WriteFile(filepath.Join(spec.Directory, "cache"), []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	launch(one)
	t.Setenv("SINAPIS_PIPELINE_CACHE_DIR", "off")
	launch(key + "off")
	t.Setenv("SINAPIS_PIPELINE_CACHE_DIR", "")
	if err := os.Remove(cache); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cache, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	launch(key + "off")
}
