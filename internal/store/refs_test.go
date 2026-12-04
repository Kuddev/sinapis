package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

func TestImportReferenceProtectionAndGC(t *testing.T) {
	c := cache(t)
	data := []byte("immutable shared base")
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	source := filepath.Join(t.TempDir(), "base")
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	result, err := c.Import(context.Background(), source, hash)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(result.Path) != hash {
		t.Fatal("CAS path does not use full hash", result.Path)
	}
	id, _ := vm.NewID()
	if err = c.SetReferences(id, []string{hash, hash}); err != nil {
		t.Fatal(err)
	}
	if err = c.Remove(hash); !errors.Is(err, ErrReferenced) {
		t.Fatal("referenced object removed", err)
	}
	if n, err := c.GC(context.Background()); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if err = c.ReleaseReferences(id); err != nil {
		t.Fatal(err)
	}
	if n, err := c.GC(context.Background()); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	bad := sha256.Sum256([]byte("different"))
	badHash := hex.EncodeToString(bad[:])
	if _, err = c.Import(context.Background(), source, badHash); err == nil {
		t.Fatal("mismatched import accepted")
	}
	path, _ := c.Path(badHash)
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("bad import published")
	}
}
func TestLegacyObjectIsMigratedAndReverified(t *testing.T) {
	c := cache(t)
	data := []byte("legacy base")
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	canonical, _ := c.Path(hash)
	if err := os.MkdirAll(filepath.Dir(canonical), 0700); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(filepath.Dir(canonical), hash[2:])
	if err := os.WriteFile(legacy, data, 0600); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "source")
	os.WriteFile(source, data, 0600)
	result, err := c.Import(context.Background(), source, hash)
	if err != nil || !result.Reused {
		t.Fatal(result, err)
	}
	if _, err = os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("legacy name retained")
	}
	entries, err := c.List()
	if err != nil || len(entries) != 1 || entries[0].SHA256 != hash {
		t.Fatal(entries, err)
	}
}
func TestMalformedReferencesStopGC(t *testing.T) {
	c := cache(t)
	id, _ := vm.NewID()
	if err := c.SetReferences(id, nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(c.Root, "refs", id+".json")
	os.WriteFile(path, []byte("broken"), 0600)
	if err := c.Remove(hex.EncodeToString(make([]byte, 32))); err == nil {
		t.Fatal("ignored corrupt reference metadata")
	}
}

func TestDataRootMovesPreviewCacheWithoutRewritingObjects(t *testing.T) {
	data := t.TempDir()
	legacy := filepath.Join(data, "downloads")
	if err := os.MkdirAll(legacy, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "receipt"), []byte("retained"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := DataRoot(data)
	if err != nil || root != filepath.Join(data, "store") {
		t.Fatal(root, err)
	}
	content, err := os.ReadFile(filepath.Join(root, "receipt"))
	if err != nil || string(content) != "retained" {
		t.Fatal(err)
	}
	again, err := DataRoot(data)
	if err != nil || again != root {
		t.Fatal(again, err)
	}
}
