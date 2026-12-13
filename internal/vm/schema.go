package vm

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

const SchemaVersion = 1
const maxMetadataBytes = 1 << 20

var ErrFutureSchema = errors.New("VM schema is newer than this application")

// Disk declares an overlay owned by this VM and an immutable CAS backing object.
// Creating the qcow2 overlay belongs to an engine capability, not metadata I/O.
type Disk struct {
	Overlay       string `json:"overlay" toml:"overlay"`
	BackingSHA256 string `json:"backing_sha256" toml:"backing_sha256"`
	Format        string `json:"format" toml:"format"`
}
type packageOS struct {
	Family  string `toml:"family"`
	Version string `toml:"version"`
	Build   string `toml:"build"`
}
type packageResources struct {
	CPU    int `toml:"cpu"`
	RAMMB  int `toml:"ram_mb"`
	DiskGB int `toml:"disk_gb"`
}
type packageRuntime struct {
	Binary         string `toml:"binary"`
	ExternalBundle string `toml:"external_bundle,omitempty"`
	Endpoint       string `toml:"endpoint,omitempty"`
	CID            uint32 `toml:"cid"`
	DisplayHz      int    `toml:"display_hz,omitempty"`
	LegacyID       string `toml:"legacy_id,omitempty"`
	LegacySHA256   string `toml:"legacy_sha256,omitempty"`
}
type packageDocument struct {
	SchemaVersion int              `toml:"schema_version"`
	ID            string           `toml:"id"`
	Name          string           `toml:"name"`
	Engine        string           `toml:"engine"`
	OS            packageOS        `toml:"os"`
	Model         string           `toml:"model"`
	Resources     packageResources `toml:"resources"`
	Created       time.Time        `toml:"created"`
	Updated       time.Time        `toml:"updated"`
	Runtime       packageRuntime   `toml:"runtime"`
	Disks         []Disk           `toml:"disks,omitempty"`
}

func document(s Spec) packageDocument {
	return packageDocument{SchemaVersion: SchemaVersion, ID: s.ID, Name: s.Name, Engine: s.Engine, OS: packageOS{s.System, s.Version, s.Build}, Model: s.Model, Resources: packageResources{s.CPUs, ramMB(s), s.DiskGiB}, Created: s.Created, Updated: s.Updated, Runtime: packageRuntime{Binary: s.Runtime, ExternalBundle: s.Directory, Endpoint: s.Endpoint, CID: s.CID, DisplayHz: s.DisplayHz, LegacyID: s.LegacyID, LegacySHA256: s.LegacySHA256}, Disks: append([]Disk(nil), s.Disks...)}
}
func decodeDocument(data []byte, id string) (Spec, error) {
	if len(data) > maxMetadataBytes {
		return Spec{}, errors.New("VM metadata exceeds 1 MiB")
	}
	var header struct {
		SchemaVersion int `toml:"schema_version"`
	}
	if err := toml.Unmarshal(data, &header); err != nil {
		return Spec{}, err
	}
	if header.SchemaVersion > SchemaVersion {
		return Spec{}, fmt.Errorf("%w: %d", ErrFutureSchema, header.SchemaVersion)
	}
	if header.SchemaVersion != SchemaVersion {
		return Spec{}, fmt.Errorf("unsupported VM schema %d", header.SchemaVersion)
	}
	var d packageDocument
	if err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&d); err != nil {
		return Spec{}, fmt.Errorf("decode vm.toml: %w", err)
	}
	if d.ID != id || !ValidID(d.ID) {
		return Spec{}, errors.New("VM id does not match its package directory")
	}
	if d.Resources.RAMMB < 0 || d.Resources.RAMMB > 128*1024 {
		return Spec{}, errors.New("ram_mb outside supported range")
	}
	s := Spec{ID: d.ID, Name: d.Name, Engine: d.Engine, System: d.OS.Family, Version: d.OS.Version, Build: d.OS.Build, Model: d.Model, CPUs: d.Resources.CPU, MemoryMB: d.Resources.RAMMB, MemoryGiB: (d.Resources.RAMMB + 1023) / 1024, DiskGiB: d.Resources.DiskGB, Created: d.Created, Updated: d.Updated, Directory: d.Runtime.ExternalBundle, Runtime: d.Runtime.Binary, Endpoint: d.Runtime.Endpoint, CID: d.Runtime.CID, DisplayHz: d.Runtime.DisplayHz, LegacyID: d.Runtime.LegacyID, LegacySHA256: d.Runtime.LegacySHA256, Disks: d.Disks}
	if s.Created.IsZero() || s.Updated.IsZero() || s.Updated.Before(s.Created) {
		return Spec{}, errors.New("VM timestamps are missing or out of order")
	}
	return s, s.Validate()
}
func validateDisks(disks []Disk) error {
	names := map[string]bool{}
	for _, disk := range disks {
		if disk.Format != "qcow2" || !packageRelative(disk.Overlay) || !strings.HasPrefix(filepath.ToSlash(disk.Overlay), "disks/") {
			return errors.New("disk overlay must be a package-relative qcow2 path under disks/")
		}
		if names[disk.Overlay] {
			return errors.New("duplicate disk overlay")
		}
		names[disk.Overlay] = true
		raw, err := hex.DecodeString(disk.BackingSHA256)
		if err != nil || len(raw) != 32 || strings.ToLower(disk.BackingSHA256) != disk.BackingSHA256 {
			return errors.New("disk backing must be a canonical SHA-256")
		}
	}
	return nil
}
func packageRelative(path string) bool {
	if path == "" || filepath.IsAbs(path) || strings.ContainsAny(path, "\\\x00\r\n:") {
		return false
	}
	return filepath.ToSlash(filepath.Clean(path)) == path && path != "." && path != ".." && !strings.HasPrefix(path, "../")
}

func ramMB(s Spec) int {
	if s.MemoryMB > 0 {
		return s.MemoryMB
	}
	return s.MemoryGiB * 1024
}
