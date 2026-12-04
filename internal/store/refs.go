package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/vm"
)

var ErrReferenced = errors.New("CAS object is referenced by a VM")

type References struct {
	SchemaVersion int      `json:"schema_version"`
	VMID          string   `json:"vm_id"`
	Objects       []string `json:"objects"`
}

func (c *Cache) refsLock() (*filelock.Lock, error) {
	if err := os.MkdirAll(c.Root, 0700); err != nil {
		return nil, err
	}
	return filelock.Acquire(filepath.Join(c.Root, "refs.lock"))
}
func (c *Cache) SetReferences(id string, objects []string) error {
	if !vm.ValidID(id) {
		return errors.New("CAS reference owner requires UUIDv7")
	}
	if len(objects) > 4096 {
		return errors.New("too many CAS references")
	}
	seen := map[string]bool{}
	canonical := make([]string, 0, len(objects))
	for _, hash := range objects {
		if _, err := c.Path(hash); err != nil {
			return err
		}
		hash = strings.ToLower(hash)
		if !seen[hash] {
			canonical = append(canonical, hash)
			seen[hash] = true
		}
	}
	sort.Strings(canonical)
	lock, err := c.refsLock()
	if err != nil {
		return err
	}
	defer lock.Close()
	root, err := os.OpenRoot(c.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = root.Mkdir("refs", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := root.Lstat("refs")
	if err != nil || !info.IsDir() {
		return errors.New("CAS refs must be an ordinary directory")
	}
	data, err := json.Marshal(References{1, id, canonical})
	if err != nil {
		return err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := "refs/.write-" + hex.EncodeToString(nonce[:])
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return root.Rename(tmp, "refs/"+id+".json")
}
func (c *Cache) ReleaseReferences(id string) error {
	if !vm.ValidID(id) {
		return errors.New("CAS reference owner requires UUIDv7")
	}
	lock, err := c.refsLock()
	if err != nil {
		return err
	}
	defer lock.Close()
	root, err := os.OpenRoot(c.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	err = root.Remove("refs/" + id + ".json")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
func (c *Cache) referenced(hash string) (bool, error) {
	root, err := os.OpenRoot(c.Root)
	if err != nil {
		return false, err
	}
	defer root.Close()
	info, err := root.Lstat("refs")
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, errors.New("CAS refs is not an ordinary directory")
	}
	dir, err := root.Open("refs")
	if err != nil {
		return false, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if !vm.ValidID(strings.TrimSuffix(entry.Name(), ".json")) || !entry.Type().IsRegular() {
			return false, errors.New("invalid CAS reference file")
		}
		f, err := root.Open("refs/" + entry.Name())
		if err != nil {
			return false, err
		}
		data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
		f.Close()
		if err != nil {
			return false, err
		}
		if len(data) > 1<<20 {
			return false, errors.New("CAS references exceed limit")
		}
		var refs References
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&refs); err != nil {
			return false, err
		}
		if err = decoder.Decode(new(any)); err != io.EOF {
			return false, errors.New("trailing CAS reference data")
		}
		if refs.SchemaVersion != 1 || refs.VMID+".json" != entry.Name() || len(refs.Objects) > 4096 {
			return false, errors.New("invalid CAS references")
		}
		for _, object := range refs.Objects {
			if _, err = c.Path(object); err != nil {
				return false, err
			}
			if strings.EqualFold(object, hash) {
				return true, nil
			}
		}
	}
	return false, nil
}
func (c *Cache) GC(ctx context.Context) (int, error) {
	entries, err := c.List()
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		if err = ctx.Err(); err != nil {
			return removed, err
		}
		if entry.Partial {
			continue
		}
		err = c.Remove(entry.SHA256)
		if errors.Is(err, ErrReferenced) || errors.Is(err, filelock.ErrBusy) {
			continue
		}
		if err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// Import verifies a supplied image against its expected content hash before it
// becomes a shared object. An observed hash alone is not an authenticity claim.
func (c *Cache) Import(ctx context.Context, path, expected string) (Result, error) {
	destination, err := c.Path(expected)
	if err != nil {
		return Result{}, err
	}
	expected = strings.ToLower(expected)
	stat, err := os.Lstat(path)
	if err != nil {
		return Result{}, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > maxArtifactBytes {
		return Result{}, errors.New("invalid import source")
	}
	source, err := os.Open(path)
	if err != nil {
		return Result{}, err
	}
	defer source.Close()
	opened, err := source.Stat()
	if err != nil || !os.SameFile(stat, opened) {
		return Result{}, errors.New("import source changed")
	}
	disk, err := openCacheFiles(c.Root, expected)
	if err != nil {
		return Result{}, err
	}
	defer disk.Close()
	lock, err := filelock.Acquire(destination + ".lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	if err = disk.migrateLegacy(filepath.Dir(destination)); err != nil {
		return Result{}, err
	}
	if err = disk.regular(""); err == nil {
		existing, err := disk.Open(disk.name)
		if err != nil {
			return Result{}, err
		}
		defer existing.Close()
		n, hash, err := verify(ctx, existing, nil)
		if err != nil {
			return Result{}, err
		}
		if hash != expected {
			return Result{}, errors.New("existing CAS object is corrupt")
		}
		return Result{Path: destination, Bytes: n, SHA256: hash, Reused: true}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return Result{}, err
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	tmp := ".import-" + hex.EncodeToString(nonce[:])
	out, err := disk.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Result{}, err
	}
	defer disk.Remove(tmp)
	defer out.Close()
	hash := sha256.New()
	buffer := make([]byte, 1<<20)
	var total int64
	for {
		if err = ctx.Err(); err != nil {
			return Result{}, err
		}
		n, readErr := source.Read(buffer)
		if n > 0 {
			total += int64(n)
			if total > maxArtifactBytes {
				return Result{}, errors.New("import grew past limit")
			}
			if _, err = io.MultiWriter(out, hash).Write(buffer[:n]); err != nil {
				return Result{}, err
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return Result{}, readErr
		}
	}
	if hex.EncodeToString(hash.Sum(nil)) != expected {
		return Result{}, errors.New("import SHA-256 does not match")
	}
	if err = out.Sync(); err != nil {
		return Result{}, err
	}
	if err = out.Close(); err != nil {
		return Result{}, err
	}
	if err = disk.Rename(tmp, disk.name); err != nil {
		return Result{}, err
	}
	return Result{Path: destination, Bytes: total, SHA256: expected}, nil
}
