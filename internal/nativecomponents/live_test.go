package nativecomponents

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/store"
)

// Installs the actual pinned Windows packages, including DLLs and notices, on
// any host. Executing the helpers and restoring iOS require a Windows runner.
func TestLiveWindowsPackages(t *testing.T) {
	if os.Getenv("SINAPIS_LIVE_COMPONENTS") != "1" {
		t.Skip("set SINAPIS_LIVE_COMPONENTS=1 to download pinned native components")
	}
	root := t.TempDir()
	cache, err := store.New(filepath.Join(root, "cache"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	i := Installer{Root: filepath.Join(root, "installed"), Cache: cache}
	for _, p := range WindowsPackages() {
		t.Run(p.ID, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			first, err := i.Ensure(ctx, p, nil)
			if err != nil {
				t.Fatal(err)
			}
			again, err := i.Ensure(ctx, p, nil)
			if err != nil || !again.Reused {
				t.Fatal(again, err)
			}
			key, _ := p.key()
			if err = verifyInstallation(ctx, first.Directory, key, p.Required); err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: pinned download, complete extraction and installed-file verification passed", p.ID)
		})
	}
}
