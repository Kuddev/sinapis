package cli

import (
	"testing"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestTranslationThreadPreferencesThroughDaemon(t *testing.T) {
	root, _ := startDiskDaemon(t, t.TempDir(), t.TempDir())
	client := apiv1.NewClient(root)
	defer client.Close()
	client.NoStart = true
	snap, err := client.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	settings := snap.Settings
	for _, threads := range []int{2, 4, 6, 8, 12, 16, 0, 3, -1, 32} {
		settings.TranslationThreads = threads
		_, err := client.Run(t.Context(), uiapi.Request{Action: "settings", Settings: &settings}, nil)
		if threads == 3 || threads < 0 || threads == 32 {
			if err == nil {
				t.Fatalf("accepted %d threads", threads)
			}
			continue
		}
		if err != nil {
			t.Fatalf("saving %d threads: %v", threads, err)
		}
		restored, err := client.Load(t.Context())
		if err != nil || restored.Settings.TranslationThreads != threads {
			t.Fatalf("restoring %d threads: got %d, %v", threads, restored.Settings.TranslationThreads, err)
		}
	}
}
