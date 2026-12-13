package nativecomponents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/store"
)

type Installer struct {
	Root  string
	Cache *store.Cache
}

type Installation struct {
	Directory string
	Reused    bool
}

type receipt struct {
	Schema     int                      `json:"schema"`
	PackageKey string                   `json:"package_key"`
	Files      map[string]installedFile `json:"files"`
}

// Ensure installs the complete package into a version-specific directory. A
// failed download or extraction leaves the previous installation untouched.
// Retries reuse verified downloads; damaged managed installations are replaced
// only after their replacement is fully staged and checked.
func (i Installer) Ensure(ctx context.Context, p Package, emit func(store.Progress)) (Installation, error) {
	key, err := p.key()
	if err != nil {
		return Installation{}, err
	}
	if !filepath.IsAbs(i.Root) || i.Cache == nil {
		return Installation{}, errors.New("component installation requires an absolute root and a download cache")
	}
	if err := ctx.Err(); err != nil {
		return Installation{}, err
	}
	if err := os.MkdirAll(i.Root, 0700); err != nil {
		return Installation{}, err
	}
	base, err := os.OpenRoot(i.Root)
	if err != nil {
		return Installation{}, err
	}
	defer base.Close()
	if err = base.Mkdir(p.ID, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return Installation{}, err
	}
	info, err := base.Lstat(p.ID)
	if err != nil || !info.IsDir() {
		return Installation{}, fmt.Errorf("component directory is not a regular directory: %s", p.ID)
	}
	parent := filepath.Join(i.Root, p.ID)
	lock, err := filelock.Acquire(filepath.Join(parent, ".install.lock"))
	if err != nil {
		return Installation{}, err
	}
	defer lock.Close()
	destination := filepath.Join(parent, key)
	info, statErr := os.Lstat(destination)
	if statErr == nil && !info.IsDir() {
		return Installation{}, errors.New("component destination is not a regular directory")
	}
	if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return Installation{}, statErr
	}
	if statErr == nil {
		if err = verifyInstallation(ctx, destination, key, p.Required); err == nil {
			return Installation{Directory: destination, Reused: true}, nil
		}
		if ctx.Err() != nil {
			return Installation{}, ctx.Err()
		}
	}
	stage, err := os.MkdirTemp(parent, ".install-")
	if err != nil {
		return Installation{}, err
	}
	keepStage := false
	defer func() {
		if !keepStage {
			os.RemoveAll(stage)
		}
	}()
	output := filepath.Join(stage, "files")
	if err = os.Mkdir(output, 0700); err != nil {
		return Installation{}, err
	}
	root, err := os.OpenRoot(output)
	if err != nil {
		return Installation{}, err
	}
	defer root.Close()
	unpack := unpacker{root: root, files: map[string]installedFile{}, names: map[string]string{}}
	for _, source := range p.Sources {
		result, err := i.Cache.Fetch(ctx, source.Artifact, emit)
		if err != nil {
			return Installation{}, fmt.Errorf("download component %s: %w", p.ID, err)
		}
		if emit != nil {
			emit(store.Progress{ID: p.ID, Stage: "install"})
		}
		if err = unpack.source(ctx, source, result.Path, stage); err != nil {
			return Installation{}, fmt.Errorf("unpack component %s: %w", p.ID, err)
		}
	}
	if err = requireFiles(unpack.files, p.Required); err != nil {
		return Installation{}, err
	}
	if err = verifyManifest(root, p.Platform, unpack.files); err != nil {
		return Installation{}, err
	}
	data, err := json.Marshal(receipt{Schema: 1, PackageKey: key, Files: unpack.files})
	if err != nil {
		return Installation{}, err
	}
	f, err := root.OpenFile(receiptName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return Installation{}, err
	}
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	err = errors.Join(writeErr, syncErr, f.Close())
	if err != nil {
		return Installation{}, err
	}
	// Windows cannot rename a directory while its os.Root handle is open.
	if err = root.Close(); err != nil {
		return Installation{}, err
	}
	if err = ctx.Err(); err != nil {
		return Installation{}, err
	}
	previous := filepath.Join(stage, "previous")
	if statErr == nil {
		// Keep the old files if Windows reports that an active helper owns them.
		if err = os.Rename(destination, previous); err != nil {
			return Installation{}, fmt.Errorf("replace component %s: %w", p.ID, err)
		}
	}
	if err = os.Rename(output, destination); err != nil {
		if statErr == nil {
			if rollback := os.Rename(previous, destination); rollback != nil {
				// Do not remove the previous copy if restoring its original path fails.
				keepStage = true
				return Installation{}, errors.Join(err, rollback, fmt.Errorf("component recovery files: %s", previous))
			}
		}
		return Installation{}, err
	}
	if emit != nil {
		emit(store.Progress{ID: p.ID, Stage: "installed", Bytes: unpack.total, Total: unpack.total})
	}
	return Installation{Directory: destination}, nil
}

func requireFiles(files map[string]installedFile, required []string) error {
	for _, name := range required {
		if file, ok := files[name]; !ok || file.Bytes == 0 {
			return fmt.Errorf("component package is missing %s", name)
		}
	}
	return nil
}

func verifyInstallation(ctx context.Context, directory, key string, required []string) error {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.Open(receiptName)
	if err != nil {
		return err
	}
	var saved receipt
	decoder := json.NewDecoder(io.LimitReader(f, 4<<20))
	decoder.DisallowUnknownFields()
	err = decoder.Decode(&saved)
	f.Close()
	if err != nil {
		return err
	}
	if saved.Schema != 1 || saved.PackageKey != key || len(saved.Files) == 0 || len(saved.Files) > maxFiles {
		return errors.New("invalid component installation receipt")
	}
	if err = requireFiles(saved.Files, required); err != nil {
		return err
	}
	seen := 0
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("component contains a non-regular file: %s", name)
		}
		if name == receiptName {
			return nil
		}
		file, ok := saved.Files[name]
		if !ok || !safeName(name) || file.Bytes < 0 || file.Bytes > maxFileBytes {
			return fmt.Errorf("unrecorded component file: %s", name)
		}
		f, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		hash := sha256.New()
		n, err := io.Copy(hash, &contextReader{ctx, io.LimitReader(f, file.Bytes+1)})
		f.Close()
		if err != nil {
			return err
		}
		if n != file.Bytes || hex.EncodeToString(hash.Sum(nil)) != file.SHA256 {
			return fmt.Errorf("component file changed: %s", name)
		}
		seen++
		return nil
	})
	if err != nil {
		return err
	}
	if seen != len(saved.Files) {
		return errors.New("installed component files are missing")
	}
	return nil
}

func verifyManifest(root *os.Root, platform string, files map[string]installedFile) error {
	if _, ok := files["manifest.json"]; !ok {
		return nil
	}
	f, err := root.Open("manifest.json")
	if err != nil {
		return err
	}
	defer f.Close()
	var manifest struct {
		Schema   int               `json:"schema"`
		Platform string            `json:"platform"`
		Files    map[string]string `json:"files"`
	}
	if err = json.NewDecoder(io.LimitReader(f, 4<<20)).Decode(&manifest); err != nil {
		return err
	}
	if manifest.Schema != 1 || manifest.Platform != platform || len(manifest.Files) == 0 {
		return errors.New("component manifest does not match the selected platform")
	}
	for name, hash := range manifest.Files {
		if file, ok := files[name]; !ok || hash != file.SHA256 {
			return fmt.Errorf("component manifest hash mismatch: %s", name)
		}
	}
	return nil
}
