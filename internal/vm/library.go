package vm

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/pelletier/go-toml/v2"
)

type Library struct{ Root string }

func DefaultRoot() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "sinapis"), nil
}
func (l Library) Directory(id string) (string, error) {
	if ValidID(id) {
		return filepath.Join(l.Root, "vms", id), nil
	}
	if legacyID.MatchString(id) {
		if l.Root == "" {
			return filepath.Join("machines", id), nil
		}
		mapped, err := l.resolveLegacy(id)
		if err != nil {
			return "", err
		}
		return filepath.Join(l.Root, "vms", mapped), nil
	}
	return "", errors.New("无效的 VM id")
}
func (l Library) LogPath(id string) (string, error) {
	dir, err := l.Directory(id)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "logs", "engine.log"), nil
}
func (l Library) LockPath(id string) (string, error) {
	dir, err := l.Directory(id)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".lock"), nil
}
func (l Library) Read(id string) (Spec, error) {
	if legacyID.MatchString(id) {
		mapped, err := l.resolveLegacy(id)
		if err != nil {
			return Spec{}, err
		}
		id = mapped
	}
	return l.readV1(id)
}
func (l Library) readV1(id string) (Spec, error) {
	if !ValidID(id) {
		return Spec{}, errors.New("invalid UUIDv7")
	}
	dir := filepath.Join(l.Root, "vms", id)
	if err := plainDirectory(filepath.Join(l.Root, "vms"), false); err != nil {
		return Spec{}, err
	}
	if err := plainDirectory(dir, false); err != nil {
		return Spec{}, err
	}
	data, err := regularRead(filepath.Join(dir, "vm.toml"), maxMetadataBytes)
	if err != nil {
		return Spec{}, err
	}
	return decodeDocument(data, id)
}
func (l Library) List() ([]Spec, error) {
	if err := l.Migrate(); err != nil {
		return nil, err
	}
	return l.listV1()
}
func (l Library) listV1() ([]Spec, error) {
	root := filepath.Join(l.Root, "vms")
	if err := plainDirectory(root, false); errors.Is(err, os.ErrNotExist) {
		return []Spec{}, nil
	} else if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	out := []Spec{}
	for _, entry := range entries {
		if !ValidID(entry.Name()) {
			continue
		}
		if !entry.IsDir() {
			return nil, fmt.Errorf("VM package is not an ordinary directory: %s", entry.Name())
		}
		spec, err := l.readV1(entry.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, spec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created.Equal(out[j].Created) {
			return out[i].ID < out[j].ID
		}
		return out[i].Created.Before(out[j].Created)
	})
	return out, nil
}
func (l Library) lock() (*filelock.Lock, error) {
	if err := plainDirectory(l.Root, true); err != nil {
		return nil, err
	}
	return filelock.Acquire(filepath.Join(l.Root, "library.lock"))
}

// Create registers an external bundle without moving or rewriting its disks.
func (l Library) Create(spec Spec) (Spec, error) {
	return l.CreatePrepared(spec, nil)
}

// PublishBundle publishes a fully verified private stage without replacing
// an existing directory. Undo may only move that same stage back.
type PublishBundle func() (undo func() error, err error)

// CreatePrepared serializes publication and registration with all other
// library writers. A metadata sync failure after rename must keep both.
func (l Library) CreatePrepared(spec Spec, publish PublishBundle) (result Spec, err error) {
	if spec.CID == 0 {
		spec.CID = 3
	}
	if err := spec.Validate(); err != nil {
		return spec, err
	}
	lock, err := l.lock()
	if err != nil {
		return spec, err
	}
	defer lock.Close()
	if err = l.migrateLocked(); err != nil {
		return spec, err
	}
	if publish != nil {
		undo, e := publish()
		if e != nil {
			return Spec{}, e
		}
		defer func() {
			if err == nil {
				return
			}
			if ValidID(spec.ID) {
				_, check := os.Lstat(filepath.Join(l.Root, "vms", spec.ID))
				if !errors.Is(check, os.ErrNotExist) {
					return
				}
			}
			err = errors.Join(err, undo())
		}()
	}
	for _, field := range []*string{&spec.Directory, &spec.Runtime} {
		canonical, err := filepath.EvalSymlinks(*field)
		if err != nil {
			return spec, err
		}
		*field = canonical
	}
	if err = spec.Validate(); err != nil {
		return spec, err
	}
	list, err := l.listV1()
	if err != nil {
		return spec, err
	}
	if err = uniqueSpec(spec, list, ""); err != nil {
		return spec, err
	}
	spec.ID, err = NewID()
	if err != nil {
		return spec, err
	}
	spec.Created = time.Now().UTC()
	spec.Updated = spec.Created
	if spec.System == "" {
		spec.System = "ios"
	}
	if err = l.writeNew(spec); err != nil {
		return Spec{}, err
	}
	return spec, nil
}
func uniqueSpec(spec Spec, list []Spec, except string) error {
	for _, existing := range list {
		if existing.ID == except {
			continue
		}
		if existing.Name == spec.Name {
			return errors.New("设备名称已存在，请使用另一个名称")
		}
		if existing.Directory == spec.Directory {
			return errors.New("此 VM 目录已在资料库中")
		}
		if existing.CID == spec.CID {
			return fmt.Errorf("CID %d 已用于 %s", spec.CID, existing.Name)
		}
	}
	return nil
}
func (l Library) writeNew(spec Spec) error {
	if !ValidID(spec.ID) {
		return errors.New("new package requires UUIDv7")
	}
	root := filepath.Join(l.Root, "vms")
	if err := plainDirectory(root, true); err != nil {
		return err
	}
	destination := filepath.Join(root, spec.ID)
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return errors.New("VM package already exists")
	}
	stage, err := os.MkdirTemp(root, ".creating-"+spec.ID+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	for _, name := range []string{"disks", "nvram", "snapshots", "thumbs", "logs"} {
		if err = os.Mkdir(filepath.Join(stage, name), 0700); err != nil {
			return err
		}
	}
	data, err := toml.Marshal(document(spec))
	if err != nil {
		return err
	}
	if _, err = decodeDocument(data, spec.ID); err != nil {
		return err
	}
	for name, content := range map[string][]byte{"vm.toml": data, "apps.json": []byte("{\"schema_version\":1,\"apps\":[]}\n"), "snapshots/tree.json": []byte("{\"schema_version\":1,\"nodes\":[]}\n"), ".lock": {}} {
		if err = atomicWrite(filepath.Join(stage, name), content); err != nil {
			return err
		}
	}
	if err = syncDirectory(stage); err != nil {
		return err
	}
	if err = os.Rename(stage, destination); err != nil {
		return err
	}
	return syncDirectory(root)
}

// Update replaces only metadata and keeps a verified pre-write backup.
func (l Library) Update(spec Spec) (Spec, error) {
	if !ValidID(spec.ID) {
		return Spec{}, errors.New("update requires a canonical UUIDv7")
	}
	if err := spec.Validate(); err != nil {
		return Spec{}, err
	}
	lock, err := l.lock()
	if err != nil {
		return Spec{}, err
	}
	defer lock.Close()
	old, err := l.readV1(spec.ID)
	if err != nil {
		return Spec{}, err
	}
	list, err := l.listV1()
	if err != nil {
		return Spec{}, err
	}
	if err = uniqueSpec(spec, list, spec.ID); err != nil {
		return Spec{}, err
	}
	if old.Directory != spec.Directory || old.Runtime != spec.Runtime || old.CID != spec.CID {
		return Spec{}, errors.New("runtime/bundle/CID changes require an explicit engine reconfiguration")
	}
	dir, _ := l.Directory(spec.ID)
	operation, err := filelock.Acquire(filepath.Join(dir, ".lock"))
	if err != nil {
		return Spec{}, err
	}
	defer operation.Close()
	spec.Created = old.Created
	spec.Updated = time.Now().UTC()
	spec.LegacyID, spec.LegacySHA256 = old.LegacyID, old.LegacySHA256
	original, err := regularRead(filepath.Join(dir, "vm.toml"), maxMetadataBytes)
	if err != nil {
		return Spec{}, err
	}
	data, err := toml.Marshal(document(spec))
	if err != nil {
		return Spec{}, err
	}
	if _, err = decodeDocument(data, spec.ID); err != nil {
		return Spec{}, err
	}
	if err = atomicWrite(filepath.Join(dir, "vm.toml.bak"), original); err != nil {
		return Spec{}, err
	}
	if err = atomicWrite(filepath.Join(dir, "vm.toml"), data); err != nil {
		return Spec{}, err
	}
	return spec, nil
}
func (l Library) RestoreBackup(id string) (Spec, error) {
	if !ValidID(id) {
		return Spec{}, errors.New("restore requires UUIDv7")
	}
	lock, err := l.lock()
	if err != nil {
		return Spec{}, err
	}
	defer lock.Close()
	dir, _ := l.Directory(id)
	if err = plainDirectory(dir, false); err != nil {
		return Spec{}, err
	}
	operation, err := filelock.Acquire(filepath.Join(dir, ".lock"))
	if err != nil {
		return Spec{}, err
	}
	defer operation.Close()
	data, err := regularRead(filepath.Join(dir, "vm.toml.bak"), maxMetadataBytes)
	if err != nil {
		return Spec{}, err
	}
	spec, err := decodeDocument(data, id)
	if err != nil {
		return Spec{}, err
	}
	list, err := l.listV1Except(id)
	if err != nil {
		return Spec{}, err
	}
	if err = uniqueSpec(spec, list, id); err != nil {
		return Spec{}, err
	}
	if err = atomicWrite(filepath.Join(dir, "vm.toml"), data); err != nil {
		return Spec{}, err
	}
	return spec, nil
}

func (l Library) listV1Except(except string) ([]Spec, error) {
	entries, err := os.ReadDir(filepath.Join(l.Root, "vms"))
	if err != nil {
		return nil, err
	}
	var list []Spec
	for _, entry := range entries {
		if !ValidID(entry.Name()) || entry.Name() == except {
			continue
		}
		spec, err := l.readV1(entry.Name())
		if err != nil {
			return nil, err
		}
		list = append(list, spec)
	}
	return list, nil
}

// ExportMetadata returns the versioned document, independent of display names.
func (l Library) ExportMetadata(id string) ([]byte, error) {
	spec, err := l.Read(id)
	if err != nil {
		return nil, err
	}
	return json.Marshal(document(spec))
}
