package store

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/filelock"
)

// DownloadSource retains an origin download in its caller-owned workspace when
// the publisher supplies no expected digest. SHA256 is an observed local digest,
// not publisher authentication; this path never publishes a verified CAS object.
// The caller restricts the source and redirects to its trusted firmware origin.
func (c *Cache) DownloadSource(ctx context.Context, source, destination string, update func(Progress)) (Result, error) {
	if err := validateURL(source); err != nil {
		return Result{}, err
	}
	if !filepath.IsAbs(destination) {
		return Result{}, errors.New("下载暂存位置必须为绝对路径")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return Result{}, err
	}
	root, err := os.OpenRoot(filepath.Dir(destination))
	if err != nil {
		return Result{}, err
	}
	disk := &cacheFiles{Root: root, name: filepath.Base(destination)}
	defer disk.Close()
	lock, err := filelock.Acquire(destination + ".lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	notify := func(stage string, n, total, resumed int64) {
		if update != nil {
			update(Progress{ID: disk.name, Stage: stage, Bytes: n, Total: total, ResumedFrom: resumed})
		}
	}
	meta, metaErr := disk.readMetadata()
	if metaErr != nil && !errors.Is(metaErr, os.ErrNotExist) {
		return Result{}, metaErr
	}
	if meta.URL != "" && meta.URL != source {
		return Result{}, errors.New("下载来源与已保存的任务不符，未覆盖文件")
	}
	if err := disk.regular(""); err == nil {
		if metaErr != nil || meta.URL != source || meta.ObservedSHA256 == "" {
			return Result{}, errors.New("已下载文件缺少来源和摘要记录，未覆盖")
		}
		f, err := disk.Open(disk.name)
		if err != nil {
			return Result{}, err
		}
		defer f.Close()
		n, hash, err := verify(ctx, f, func(n, total int64) { notify("verify", n, total, 0) })
		if err != nil {
			return Result{}, err
		}
		if n != meta.Total || hash != meta.ObservedSHA256 {
			return Result{}, errors.New("已下载固件与保存的摘要不符，保留现场供检查")
		}
		notify("complete", n, n, 0)
		return Result{Path: destination, Bytes: n, SHA256: hash, Reused: true}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return Result{}, err
	}
	if err := disk.regular(".part"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Result{}, err
	}
	f, err := disk.OpenFile(disk.name+".part", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return Result{}, err
	}
	defer f.Close()
	initial, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return Result{}, err
	}
	if initial > 0 && (metaErr != nil || meta.URL != source) {
		return Result{}, errors.New("部分固件缺少匹配的续传记录，未修改已有文件")
	}
	// 没有独立期望哈希时，续传必须绑定实体版本，避免拼接两个不同的响应。
	if initial > 0 && (meta.ETag == "" || strings.HasPrefix(meta.ETag, "W/")) && meta.LastModified == "" {
		meta.Invalid = true
	}
	artifact := Artifact{ID: disk.name, URLs: []string{source}}
	if err = c.transfer(ctx, f, disk, artifact, source, &meta, &initial, notify); err != nil {
		return Result{}, err
	}
	n, hash, err := verify(ctx, f, func(n, total int64) { notify("verify", n, total, initial) })
	if err != nil {
		return Result{}, err
	}
	if n == 0 {
		return Result{}, errors.New("下载源返回空文件")
	}
	meta.ObservedSHA256, meta.Total = hash, n
	if err = disk.writeMetadata(meta); err != nil {
		return Result{}, err
	}
	if err = f.Sync(); err != nil {
		return Result{}, err
	}
	if err = f.Close(); err != nil {
		return Result{}, err
	}
	if err = ctx.Err(); err != nil {
		return Result{}, err
	}
	if err = disk.Rename(disk.name+".part", disk.name); err != nil {
		return Result{}, err
	}
	notify("complete", n, n, initial)
	return Result{Path: destination, Bytes: n, SHA256: hash, ResumedFrom: initial}, nil
}
