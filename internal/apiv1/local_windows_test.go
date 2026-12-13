//go:build windows

package apiv1

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPipeAddressUsesNormalizedDataRoot(t *testing.T) {
	root := t.TempDir()
	want, err := address(filepath.Join(root, "library"))
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{
		root + `\unused\..\library`,
		filepath.ToSlash(filepath.Join(root, "library")),
		strings.ToUpper(filepath.Join(root, "library")),
	} {
		got, err := address(alias)
		if err != nil || got != want {
			t.Fatalf("address(%q) = %q, %v; want %q", alias, got, err, want)
		}
	}
	t.Chdir(root)
	got, err := address("library")
	if err != nil || got != want {
		t.Fatalf("relative root = %q, %v; want %q", got, err, want)
	}
	other, err := address(filepath.Join(root, "other"))
	if err != nil || other == want {
		t.Fatalf("different library shares pipe: %q, %v", other, err)
	}
}
