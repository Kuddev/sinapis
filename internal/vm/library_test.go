package vm

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPersistAndDuplicateRegistration(t *testing.T) {
	root := t.TempDir()
	bundle, runtimeDir := filepath.Join(root, "bundle"), filepath.Join(root, "runtime")
	os.MkdirAll(bundle, 0700)
	os.MkdirAll(runtimeDir, 0700)
	library := Library{Root: filepath.Join(root, "library")}
	spec, err := library.Create(Spec{Name: "Phone", Engine: "vphone-linux", Directory: bundle, Runtime: runtimeDir, CID: 3})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := library.Read(spec.ID)
	if err != nil || loaded.Name != "Phone" {
		t.Fatal(err)
	}
	if _, err := library.Create(spec); err == nil {
		t.Fatal("duplicate directory accepted")
	}
	other := filepath.Join(root, "other")
	os.MkdirAll(other, 0700)
	spec.Directory = other
	if _, err := library.Create(spec); err == nil {
		t.Fatal("duplicate CID accepted")
	}
	if _, err := library.Read("../escape"); err == nil {
		t.Fatal("path traversal accepted")
	}
}
