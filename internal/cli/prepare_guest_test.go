package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareGuestCLIValidatesFlagsAndResolvesLocalPaths(t *testing.T) {
	var out, logs bytes.Buffer
	if err := Run(context.Background(), []string{"ios", "prepare-guest", "--help"}, &out, &logs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "-originals") || !strings.Contains(logs.String(), "-firmware-helper") {
		t.Fatal("missing preparation help", logs.String())
	}
	for _, args := range [][]string{{}, {"--timeout", "0"}, {"unexpected"}, {"--payload", "base.json"}} {
		if err := Run(context.Background(), append([]string{"ios", "prepare-guest"}, args...), &out, &logs); err == nil {
			t.Fatal("invalid preparation arguments accepted", args)
		}
	}
	root := t.TempDir()
	t.Chdir(root)
	if err := os.WriteFile(filepath.Join(root, "base.json"), []byte(`{"schema":1,"model":"unsupported"}`), 0600); err != nil {
		t.Fatal(err)
	}
	err := Run(context.Background(), []string{"ios", "prepare-guest", "--payload", "base.json", "--originals", ".", "--firmware-helper", "helper", "--donor", "donor", "--output", "final.json"}, &out, &logs)
	if err == nil || !strings.Contains(err.Error(), "supports iPhone17,3") {
		t.Fatal("relative CLI paths did not reach payload validation", err)
	}
	if out.Len() != 0 {
		t.Fatal("failed preparation emitted a success result", out.String())
	}
}
