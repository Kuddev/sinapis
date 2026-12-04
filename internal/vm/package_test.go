package vm

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
)

func fixtureSpec(t *testing.T) (Library, Spec) {
	t.Helper()
	root := t.TempDir()
	bundle, runtimeDir := filepath.Join(root, "bundle"), filepath.Join(root, "runtime")
	for _, path := range []string{bundle, runtimeDir} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return Library{Root: filepath.Join(root, "library")}, Spec{Name: "Phone", Engine: "sinapis-ios", Directory: bundle, Runtime: runtimeDir, CID: 3, CPUs: 4, MemoryMB: 6144, DiskGiB: 64, DisplayHz: 120}
}

func TestPackageLayoutAndMetadataUpdate(t *testing.T) {
	l, input := fixtureSpec(t)
	spec, err := l.Create(input)
	if err != nil {
		t.Fatal(err)
	}
	if !ValidID(spec.ID) {
		t.Fatalf("not UUIDv7: %q", spec.ID)
	}
	dir, _ := l.Directory(spec.ID)
	for _, name := range []string{"vm.toml", "disks", "nvram", "snapshots/tree.json", "thumbs", "apps.json", "logs", ".lock"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(name, err)
		}
	}
	spec.Name = "Renamed"
	updated, err := l.Update(spec)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != spec.ID || !updated.Created.Equal(spec.Created) || updated.Updated.Before(spec.Updated) {
		t.Fatal("identity or timestamps changed", updated)
	}
	restored, err := l.RestoreBackup(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Name != "Phone" || restored.MemoryMB != 6144 || restored.DisplayHz != 120 {
		t.Fatalf("lost metadata: %+v", restored)
	}
	lock, err := filelock.Acquire(filepath.Join(dir, ".lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err = l.Update(spec); err == nil {
		t.Fatal("updated active VM")
	}
}

func TestFutureSchemaIsPreservedAndBackupRestoresCorruption(t *testing.T) {
	l, s := fixtureSpec(t)
	s, err := l.Create(s)
	if err != nil {
		t.Fatal(err)
	}
	s.Name = "New"
	if _, err = l.Update(s); err != nil {
		t.Fatal(err)
	}
	dir, _ := l.Directory(s.ID)
	path := filepath.Join(dir, "vm.toml")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	future := strings.Replace(string(original), "schema_version = 1", "schema_version = 2", 1)
	if err = os.WriteFile(path, []byte(future), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = l.Read(s.ID); !errors.Is(err, ErrFutureSchema) {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != future {
		t.Fatal("future metadata rewritten")
	}
	if err = os.WriteFile(path, []byte("broken = ["), 0600); err != nil {
		t.Fatal(err)
	}
	restored, err := l.RestoreBackup(s.ID)
	if err != nil || restored.Name != "Phone" {
		t.Fatal(restored, err)
	}
}

func TestLegacyMigrationResumesWithoutMovingDisks(t *testing.T) {
	l, s := fixtureSpec(t)
	oldID := strings.Repeat("a", 32)
	s.ID = oldID
	s.Created = time.Now().UTC()
	dir := filepath.Join(l.Root, "machines", oldID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "vm.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	owner, err := filelock.Acquire(filepath.Join(s.Directory, ".sinapis-owner.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err = l.Migrate(); err == nil {
		t.Fatal("migrated active legacy VM")
	}
	owner.Close()
	if err = l.Migrate(); err != nil {
		t.Fatal(err)
	}
	first, err := l.Read(oldID)
	if err != nil {
		t.Fatal(err)
	}
	if !ValidID(first.ID) || first.Directory != s.Directory || first.CID != s.CID {
		t.Fatal("migration lost runtime identity", first)
	}
	backup, err := os.ReadFile(filepath.Join(dir, "vm.json.bak"))
	if err != nil || string(backup) != string(data) {
		t.Fatal("legacy backup missing", err)
	}
	// Simulate a crash after publishing the package but before its migration marker.
	if err = os.Remove(filepath.Join(dir, "migration-v1.json")); err != nil {
		t.Fatal(err)
	}
	again, err := l.Read(oldID)
	if err != nil || again.ID != first.ID {
		t.Fatal("migration did not resume", again, err)
	}
	entries, err := l.List()
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	s.Name = "changed externally"
	data, _ = json.Marshal(s)
	os.WriteFile(filepath.Join(dir, "vm.json"), data, 0600)
	if _, err = l.Read(oldID); !errors.Is(err, ErrLegacyChanged) {
		t.Fatal("changed legacy data accepted", err)
	}
}

func TestSnapshotPathsAndGraphAreValidated(t *testing.T) {
	l, s := fixtureSpec(t)
	s, err := l.Create(s)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := NewID()
	b, _ := NewID()
	tree := SnapshotTree{SchemaVersion: 1, Nodes: []SnapshotNode{{ID: a, Name: "first", Created: time.Now(), Kind: "disk", DiskOverlay: "disks/first.qcow2"}, {ID: b, Parent: a, Name: "second", Created: time.Now(), Kind: "full", DiskOverlay: "disks/second.qcow2", MemFile: "snapshots/memory", Thumb: "thumbs/second.webp"}}}
	if err = l.SaveSnapshotTree(s.ID, tree); err != nil {
		t.Fatal(err)
	}
	tree.Nodes[0].Parent = b
	if err = l.SaveSnapshotTree(s.ID, tree); err == nil {
		t.Fatal("cycle accepted")
	}
	tree.Nodes[0].Parent = ""
	tree.Nodes[1].DiskOverlay = "../outside"
	if err = l.SaveSnapshotTree(s.ID, tree); err == nil {
		t.Fatal("escaping overlay accepted")
	}
	tree.Nodes[1].DiskOverlay = "disks/second.qcow2"
	tree.Nodes[1].MemFile = ""
	if err = l.SaveSnapshotTree(s.ID, tree); err == nil {
		t.Fatal("full snapshot without RAM accepted")
	}
	if err = l.SaveApps(s.ID, AppList{SchemaVersion: 1, Apps: []InstalledApp{{BundleID: "org.test", IconPath: "../../outside"}}}); err == nil {
		t.Fatal("escaping app icon accepted")
	}
}

func TestUUIDv7IsUniqueAndMonotonic(t *testing.T) {
	last := ""
	for i := 0; i < 10000; i++ {
		id, err := NewID()
		if err != nil || !ValidID(id) || id <= last {
			t.Fatal(i, id, last, err)
		}
		last = id
	}
}

func TestOversizedCollectionDoesNotReplaceExistingMetadata(t *testing.T) {
	l, s := fixtureSpec(t)
	s, err := l.Create(s)
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := l.Directory(s.ID)
	path := filepath.Join(dir, "apps.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	err = l.SaveApps(s.ID, AppList{SchemaVersion: 1, Apps: []InstalledApp{{BundleID: strings.Repeat("a", maxMetadataBytes)}}})
	if err == nil {
		t.Fatal("oversized metadata accepted")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatal("rejected collection overwrote prior state", err)
	}
}
