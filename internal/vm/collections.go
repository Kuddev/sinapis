package vm

import (
	"encoding/json"
	"errors"
	"github.com/Kuddev/sinapis/internal/filelock"
	"path/filepath"
	"strings"
	"time"
)

type SnapshotNode struct {
	ID          string    `json:"id"`
	Parent      string    `json:"parent"`
	Name        string    `json:"name"`
	Created     time.Time `json:"created"`
	Kind        string    `json:"kind"`
	DiskOverlay string    `json:"disk_overlay"`
	MemFile     string    `json:"mem_file,omitempty"`
	Thumb       string    `json:"thumb"`
}
type SnapshotTree struct {
	SchemaVersion int            `json:"schema_version"`
	Nodes         []SnapshotNode `json:"nodes"`
}
type InstalledApp struct {
	BundleID string `json:"bundle_id"`
	Version  string `json:"version"`
	IconPath string `json:"icon_path"`
}
type AppList struct {
	SchemaVersion int            `json:"schema_version"`
	Apps          []InstalledApp `json:"apps"`
}

func validateTree(tree SnapshotTree) error {
	if tree.SchemaVersion != SchemaVersion {
		return errors.New("unsupported snapshot tree schema")
	}
	parents := map[string]string{}
	for _, node := range tree.Nodes {
		if !ValidID(node.ID) || node.Created.IsZero() || node.Name == "" || parents[node.ID] != "" {
			return errors.New("invalid or duplicate snapshot node")
		}
		if _, ok := parents[node.ID]; ok {
			return errors.New("duplicate snapshot id")
		}
		if node.Kind != "disk" && node.Kind != "full" {
			return errors.New("snapshot kind must be disk or full")
		}
		if !packageRelative(node.DiskOverlay) || !strings.HasPrefix(node.DiskOverlay, "disks/") {
			return errors.New("snapshot overlay escapes disks/")
		}
		if node.Kind == "full" && node.MemFile == "" {
			return errors.New("full snapshot requires a memory file")
		}
		for _, path := range []string{node.MemFile, node.Thumb} {
			if path != "" && !packageRelative(path) {
				return errors.New("snapshot path escapes package")
			}
		}
		parents[node.ID] = node.Parent
	}
	for id, parent := range parents {
		seen := map[string]bool{id: true}
		for parent != "" {
			next, ok := parents[parent]
			if !ok || seen[parent] {
				return errors.New("snapshot tree has a missing parent or cycle")
			}
			seen[parent] = true
			parent = next
		}
	}
	return nil
}
func (l Library) SaveSnapshotTree(id string, tree SnapshotTree) error {
	if err := validateTree(tree); err != nil {
		return err
	}
	return l.writeCollection(id, "snapshots/tree.json", tree)
}
func (l Library) SaveApps(id string, apps AppList) error {
	if apps.SchemaVersion != SchemaVersion {
		return errors.New("unsupported apps schema")
	}
	seen := map[string]bool{}
	for _, app := range apps.Apps {
		if app.BundleID == "" || seen[app.BundleID] || (app.IconPath != "" && !packageRelative(app.IconPath)) {
			return errors.New("invalid app metadata")
		}
		seen[app.BundleID] = true
	}
	return l.writeCollection(id, "apps.json", apps)
}
func (l Library) writeCollection(id, path string, value any) error {
	spec, err := l.Read(id)
	if err != nil {
		return err
	}
	dir, _ := l.Directory(spec.ID)
	if err := plainDirectory(filepath.Dir(filepath.Join(dir, path)), false); err != nil {
		return err
	}
	lock, err := filelock.Acquire(filepath.Join(dir, ".lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > maxMetadataBytes {
		return errors.New("VM collection exceeds metadata limit")
	}
	return atomicWrite(filepath.Join(dir, path), append(data, '\n'))
}
