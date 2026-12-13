package vm

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
)

type migrationRecord struct {
	SchemaVersion int    `json:"schema_version"`
	LegacyID      string `json:"legacy_id"`
	ID            string `json:"id"`
	SourceSHA256  string `json:"source_sha256"`
}

var ErrLegacyChanged = errors.New("legacy VM metadata changed after migration")

// Migrate upgrades legacy metadata while preserving the original directory and
// external disk bundle. Calling it again reuses the recorded UUIDv7.
func (l Library) Migrate() error {
	legacy := filepath.Join(l.Root, "machines")
	if err := plainDirectory(legacy, false); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	lock, err := l.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	return l.migrateLocked()
}
func (l Library) migrateLocked() error {
	legacy := filepath.Join(l.Root, "machines")
	if err := plainDirectory(legacy, false); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	entries, err := os.ReadDir(legacy)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !legacyID.MatchString(entry.Name()) {
			continue
		}
		if !entry.IsDir() {
			return fmt.Errorf("legacy VM directory is not ordinary: %s", entry.Name())
		}
		if _, err = l.migrateOne(entry.Name()); err != nil {
			return fmt.Errorf("migrate VM %s: %w", entry.Name(), err)
		}
	}
	return nil
}
func (l Library) resolveLegacy(id string) (string, error) {
	if !legacyID.MatchString(id) {
		return "", errors.New("invalid legacy VM id")
	}
	dir := filepath.Join(l.Root, "machines", id)
	if err := plainDirectory(dir, false); err != nil {
		return "", err
	}
	if record, err := l.readMigration(id); err == nil {
		return record.ID, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	lock, err := l.lock()
	if err != nil {
		return "", err
	}
	defer lock.Close()
	return l.migrateOne(id)
}
func (l Library) readLegacy(id string) (Spec, []byte, string, error) {
	dir := filepath.Join(l.Root, "machines", id)
	if err := plainDirectory(dir, false); err != nil {
		return Spec{}, nil, "", err
	}
	data, err := regularRead(filepath.Join(dir, "vm.json"), maxMetadataBytes)
	if err != nil {
		return Spec{}, nil, "", err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var spec Spec
	if err = decoder.Decode(&spec); err != nil {
		return Spec{}, nil, "", err
	}
	if err = decoder.Decode(new(any)); err != io.EOF {
		return Spec{}, nil, "", errors.New("legacy metadata has trailing JSON")
	}
	if spec.ID != id {
		return Spec{}, nil, "", errors.New("legacy id does not match its directory")
	}
	if err = spec.Validate(); err != nil {
		return Spec{}, nil, "", err
	}
	sum := sha256.Sum256(data)
	return spec, data, hex.EncodeToString(sum[:]), nil
}
func (l Library) readMigration(id string) (migrationRecord, error) {
	var record migrationRecord
	path := filepath.Join(l.Root, "machines", id, "migration-v1.json")
	data, err := regularRead(path, maxMetadataBytes)
	if err != nil {
		return record, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&record); err != nil {
		return record, err
	}
	if err = dec.Decode(new(any)); err != io.EOF {
		return record, errors.New("migration marker has trailing JSON")
	}
	if record.SchemaVersion != SchemaVersion || record.LegacyID != id || !ValidID(record.ID) {
		return record, errors.New("invalid migration marker")
	}
	_, _, hash, err := l.readLegacy(id)
	if err != nil {
		return record, err
	}
	if hash != record.SourceSHA256 {
		return record, ErrLegacyChanged
	}
	spec, err := l.readV1(record.ID)
	if err != nil {
		return record, err
	}
	if spec.LegacyID != id || spec.LegacySHA256 != hash {
		return record, errors.New("migration marker and package disagree")
	}
	return record, nil
}
func (l Library) migrateOne(oldID string) (string, error) {
	if record, err := l.readMigration(oldID); err == nil {
		return record.ID, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	spec, data, hash, err := l.readLegacy(oldID)
	if err != nil {
		return "", err
	}
	// An old engine may still be using the old package. Leave it untouched until
	// its bundle lock is free; no PID guessing or process signaling is involved.
	owner, err := filelock.Acquire(filepath.Join(spec.Directory, ".sinapis-owner.lock"))
	if err != nil {
		return "", err
	}
	defer owner.Close()
	packages, err := l.listV1()
	if err != nil {
		return "", err
	}
	for _, existing := range packages {
		if existing.LegacyID == oldID {
			if existing.LegacySHA256 != hash {
				return "", ErrLegacyChanged
			}
			return existing.ID, l.writeMigration(oldID, existing.ID, hash)
		}
	}
	oldDir := filepath.Join(l.Root, "machines", oldID)
	backup := filepath.Join(oldDir, "vm.json.bak")
	if previous, readErr := regularRead(backup, maxMetadataBytes); readErr == nil {
		if !bytes.Equal(previous, data) {
			return "", errors.New("legacy backup differs; refusing to replace it")
		}
	} else if errors.Is(readErr, os.ErrNotExist) {
		if err = atomicWrite(backup, data); err != nil {
			return "", err
		}
	} else {
		return "", readErr
	}
	spec.ID, err = NewID()
	if err != nil {
		return "", err
	}
	spec.LegacyID, spec.LegacySHA256 = oldID, hash
	if spec.Created.IsZero() {
		spec.Created = time.Now().UTC()
	}
	spec.Updated = spec.Created
	if spec.System == "" {
		spec.System = "ios"
	}
	if err = uniqueSpec(spec, packages, ""); err != nil {
		return "", err
	}
	if err = l.writeNew(spec); err != nil {
		return "", err
	}
	// A crash here is recovered by the LegacyID/source hash embedded in vm.toml.
	if err = l.writeMigration(oldID, spec.ID, hash); err != nil {
		return "", err
	}
	return spec.ID, nil
}
func (l Library) writeMigration(oldID, id, hash string) error {
	data, err := json.MarshalIndent(migrationRecord{SchemaVersion, oldID, id, hash}, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(l.Root, "machines", oldID, "migration-v1.json"), append(data, '\n'))
}
