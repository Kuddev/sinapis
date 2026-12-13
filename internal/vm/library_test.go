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

func TestPreparedBundleRegistration(t *testing.T) {
	root := t.TempDir()
	lib := Library{Root: filepath.Join(root, "library")}
	s := Spec{Name: "Mac", Engine: "sinapis-ios", System: "macos", Model: "VirtualMac2,1", Directory: filepath.Join(root, "Mac"), Runtime: t.TempDir(), CID: 4}
	stage := filepath.Join(root, "staging")
	publish := func() (func() error, error) {
		return func() error { return os.Rename(s.Directory, stage) }, os.Rename(stage, s.Directory)
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.CreatePrepared(s, publish); err != nil {
		t.Fatal(err)
	}
	first := s.Directory
	s.Directory = filepath.Join(root, "another")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.CreatePrepared(s, publish); err == nil {
		t.Fatal("accepted duplicate")
	}
	if _, err := os.Stat(s.Directory); !os.IsNotExist(err) {
		t.Fatal("publication leaked", err)
	}
	for _, dir := range []string{stage, first} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatal(err)
		}
	}
}
