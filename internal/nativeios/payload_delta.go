package nativeios

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/iosbuild"
)

// A delta adds small prepared components to an immutable local payload.
// It never supplies paths to the recipient's existing sources.
type payloadDelta struct {
	Schema      int                  `json:"schema"`
	BaseSHA256  string               `json:"base_sha256"`
	Files       []iosbuild.GuestFile `json:"files"`
	Directories []GuestDirectory     `json:"directories,omitempty"`
	Aliases     []GuestAlias         `json:"aliases,omitempty"`
}

type PayloadDeltaResult struct {
	Directory string `json:"directory"`
	SHA256    string `json:"delta_sha256"`
	Manifest  string `json:"manifest,omitempty"`
	Reused    int    `json:"reused"`
	Files     int    `json:"added_files"`
	Bytes     int64  `json:"added_bytes"`
}

func deltaBase(name string) (InstallPayload, string, error) {
	var p InstallPayload
	hash, err := readPayloadJSON(name, &p)
	if err != nil {
		return p, "", err
	}
	for _, f := range p.Files {
		if f.APFSPath != "" {
			return p, "", errors.New("增量基础清单须使用普通文件或 Zstd 文件")
		}
	}
	return p, hash, checkBulkManifest(p)
}

func additions[T comparable](base, full []T) []T {
	known := make(map[T]bool, len(base))
	for _, entry := range base {
		known[entry] = true
	}
	var added []T
	for _, entry := range full {
		if !known[entry] {
			added = append(added, entry)
		}
	}
	return added
}

func (d payloadDelta) merge(base InstallPayload) (InstallPayload, int64, error) {
	if d.Schema != 1 || len(d.Files) == 0 {
		return InstallPayload{}, 0, errors.New("需要包含新增文件的版本 1 增量")
	}
	var size int64
	for _, f := range d.Files {
		if f.APFSPath != "" || f.Bytes < 0 || f.Bytes > (256<<20)-size {
			return InstallPayload{}, 0, errors.New("新增文件不支持 APFS 引用，合计不能超过 256 MiB")
		}
		size += f.Bytes
	}
	base.Files = append(base.Files, d.Files...)
	base.Directories = append(base.Directories, d.Directories...)
	base.Aliases = append(base.Aliases, d.Aliases...)
	return base, size, checkPayloadLayout(base)
}

// ExportPayloadDelta needs only the receiver's manifest, not its payload tree.
func ExportPayloadDelta(ctx context.Context, baseName, fullName, parent string) (PayloadDeltaResult, error) {
	var empty PayloadDeltaResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if !absolute(baseName) || !absolute(fullName) || !absolute(parent) {
		return empty, errors.New("增量导出需要绝对路径")
	}
	base, hash, err := deltaBase(baseName)
	if err != nil {
		return empty, err
	}
	full, err := readBulkManifest(filepath.Dir(fullName), fullName)
	if err != nil {
		return empty, err
	}
	d := payloadDelta{
		Schema: 1, BaseSHA256: hash,
		Directories: additions(base.Directories, full.Directories),
		Aliases:     additions(base.Aliases, full.Aliases),
	}
	known := make(map[string]iosbuild.GuestFile, len(base.Files))
	for _, f := range base.Files {
		known[f.Target] = f
	}
	for _, f := range full.Files {
		old, ok := known[f.Target]
		if !ok {
			d.Files = append(d.Files, f)
			continue
		}
		if old.SHA256 != f.SHA256 || old.Bytes != f.Bytes || old.Mode != f.Mode || old.PreviousSHA256 != f.PreviousSHA256 {
			return empty, fmt.Errorf("增量与已有文件冲突：%s", f.Target)
		}
		delete(known, f.Target)
	}
	if len(known) != 0 {
		return empty, errors.New("来源清单未覆盖全部基础文件")
	}
	_, size, err := d.merge(base)
	if err != nil {
		return empty, err
	}
	source := filepath.Dir(fullName)
	if err := iosbuild.CheckGuestFiles(ctx, source, d.Files); err != nil {
		return empty, err
	}
	stage, err := os.MkdirTemp(parent, "payload-delta-")
	if err != nil {
		return empty, err
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stage)
		}
	}()
	if err := d.copyFiles(ctx, source, stage); err != nil {
		return empty, err
	}
	name := filepath.Join(stage, "delta.json")
	if err := writeJSON(name, d); err != nil {
		return empty, err
	}
	n, sum, err := digestFile(ctx, name)
	if err != nil || n > 32<<20 {
		return empty, errors.Join(err, errors.New("增量清单不可读或超过 32 MiB"))
	}
	published = true
	return PayloadDeltaResult{Directory: stage, SHA256: sum, Reused: len(base.Files), Files: len(d.Files), Bytes: size}, nil
}

func (d *payloadDelta) copyFiles(ctx context.Context, source, stage string) error {
	s, err := iosbuild.OpenGuestSources(source)
	if err != nil {
		return err
	}
	for i, f := range d.Files {
		name := fmt.Sprintf("%05d", i)
		err := s.Read(ctx, f, func(r io.Reader) error {
			out, err := os.OpenFile(filepath.Join(stage, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			for left := f.Bytes; left > 0; {
				if err = ctx.Err(); err != nil {
					break
				}
				n, copyErr := io.CopyN(out, r, min(left, 1<<20))
				if copyErr != nil {
					err = copyErr
					break
				}
				left -= n
			}
			return errors.Join(err, out.Sync(), out.Close())
		})
		if err != nil {
			return errors.Join(err, s.Close())
		}
		d.Files[i].Source, d.Files[i].ZstdBytes = name, 0
	}
	return errors.Join(s.Close(), iosbuild.CheckGuestFiles(ctx, stage, d.Files))
}

// ApplyPayloadDelta references the transferred directory in place. All base
// and added bytes must pass the normal installer checks before publication.
func ApplyPayloadDelta(ctx context.Context, baseName, dir, expected, output string) (PayloadDeltaResult, error) {
	var empty PayloadDeltaResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	root := filepath.Dir(baseName)
	dir = filepath.Clean(dir)
	if !absolute(baseName) || !absolute(output) || filepath.Dir(output) != root || filepath.Dir(dir) != root || dir == root {
		return empty, errors.New("增量目录和新清单须与基础清单位于同一目录")
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return empty, errors.New("增量必须位于普通目录中")
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		return empty, errors.New("输出清单必须为新文件")
	}
	base, hash, err := deltaBase(baseName)
	if err != nil {
		return empty, err
	}
	var d payloadDelta
	sum, err := readPayloadJSON(filepath.Join(dir, "delta.json"), &d)
	if err != nil {
		return empty, err
	}
	if sum != expected || d.BaseSHA256 != hash {
		return empty, errors.New("增量或基础清单 SHA-256 不匹配")
	}
	for i, f := range d.Files {
		if f.Source != fmt.Sprintf("%05d", i) || f.ZstdBytes != 0 {
			return empty, errors.New("增量只能引用本目录中按序编号的普通文件")
		}
		d.Files[i].Source = filepath.Base(dir) + "/" + f.Source
	}
	p, size, err := d.merge(base)
	if err != nil {
		return empty, err
	}
	// Fail on transfer damage before decoding gigabytes of local caches.
	if err := iosbuild.CheckGuestFiles(ctx, root, d.Files); err != nil {
		return empty, err
	}
	if err := iosbuild.CheckGuestFiles(ctx, root, base.Files); err != nil {
		return empty, err
	}
	stage, err := os.MkdirTemp(root, ".delta-publish-")
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(stage)
	if err := publishBulkManifest(ctx, stage, output, p); err != nil {
		return empty, err
	}
	return PayloadDeltaResult{Directory: dir, SHA256: sum, Manifest: output, Reused: len(base.Files), Files: len(d.Files), Bytes: size}, nil
}
