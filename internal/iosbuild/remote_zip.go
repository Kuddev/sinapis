package iosbuild

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// ErrRangeUnsupported indicates the remote HTTP endpoint does not advertise
// byte-range downloads; callers should fall back to full archive fetch.
var ErrRangeUnsupported = errors.New("远端服务器不支持 HTTP Range 断点分片读取")

const (
	remoteZIPTailPrefetch = 256 << 10 // covers typical ZIP/ZIP64 EOCD + Central Directory
	remoteZIPChunkBytes   = 4 << 20   // 4 MiB parallel range chunk for Store entries
	remoteZIPMaxWorkers   = 8
)

// RemoteZIP reads a remote IPSW / CloudOS ZIP64 archive over HTTP Range without
// downloading the entire 10+ GiB archive to disk. Works identically on Windows and Linux.
type RemoteZIP struct {
	URL    string
	Size   int64
	ETag   string
	Reader *zip.Reader
	source *remoteRangeReaderAt
}

// CloudOSMergeMatcher selects only the CloudOS IPSW entries actually consumed
// by MergeRestoreTree and inspectTree, skipping multi-gigabyte unused rootfs
// payloads (*.dmg.aea) during HTTP Range extraction on both Windows and Linux.
func CloudOSMergeMatcher(name string) bool {
	cleaned := strings.TrimSuffix(name, "/")
	if cleaned == "BuildManifest.plist" || cleaned == "Restore.plist" {
		return true
	}
	for _, prefix := range []string{
		"Firmware/agx/",
		"Firmware/all_flash/",
		"Firmware/ane/",
		"Firmware/dfu/",
		"Firmware/pmp/",
	} {
		if cleaned == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(name, prefix) {
			return true
		}
	}
	if !strings.Contains(cleaned, "/") {
		return strings.HasPrefix(cleaned, "kernelcache.") || strings.HasSuffix(cleaned, ".dmg")
	}
	if path.Dir(cleaned) == "Firmware" {
		base := path.Base(cleaned)
		return strings.HasSuffix(base, ".im4p") || strings.HasSuffix(base, ".dmg.trustcache")
	}
	return false
}

type RemoteExtractOptions struct {
	Concurrency int
	ChunkBytes  int64
	Progress    func(entry string, done, total int64)
}

type RemoteExtractedFile struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// OpenRemoteZIP probes the remote archive via HTTP HEAD and opens its ZIP64
// Central Directory using tail-cached HTTP Range reads.
func OpenRemoteZIP(ctx context.Context, client *http.Client, rawURL string) (*RemoteZIP, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HEAD %s 返回 HTTP %d", rawURL, resp.StatusCode)
	}
	if resp.ContentLength <= 0 {
		return nil, ErrRangeUnsupported
	}
	if !strings.Contains(strings.ToLower(resp.Header.Get("Accept-Ranges")), "bytes") {
		return nil, ErrRangeUnsupported
	}
	src := &remoteRangeReaderAt{
		ctx:    ctx,
		client: client,
		url:    rawURL,
		size:   resp.ContentLength,
		etag:   resp.Header.Get("ETag"),
	}
	if err := src.prefetchTail(ctx); err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(src, src.size)
	if err != nil {
		return nil, fmt.Errorf("解析远端 ZIP 目录失败：%w", err)
	}
	return &RemoteZIP{
		URL:    rawURL,
		Size:   src.size,
		ETag:   src.etag,
		Reader: zr,
		source: src,
	}, nil
}

// RangeRequests returns the number of HTTP Range GET calls performed so far.
func (rz *RemoteZIP) RangeRequests() int64 { return rz.source.requests.Load() }

// Inspect validates product/board metadata directly against the remote ZIP
// without downloading the full IPSW.
func (rz *RemoteZIP) Inspect(expectedProduct, expectedBoard string) (FirmwareInfo, error) {
	return inspectArchive(rz.Reader, rz.Size, expectedProduct, expectedBoard)
}

// ExtractSelected downloads only matching entries directly into destDir,
// eliminating the need to store a duplicate 10+ GiB .ipsw file on disk.
// Large uncompressed (Store) entries are fetched with parallel HTTP Range
// chunks directly via WriteAt and verified with SHA-256.
func (rz *RemoteZIP) ExtractSelected(ctx context.Context, destDir string, match func(name string) bool, opts RemoteExtractOptions) ([]RemoteExtractedFile, error) {
	if match == nil {
		return nil, errors.New("必须提供条目过滤函数")
	}
	workers := opts.Concurrency
	if workers <= 0 {
		workers = 4
	}
	if workers > remoteZIPMaxWorkers {
		workers = remoteZIPMaxWorkers
	}
	chunkBytes := opts.ChunkBytes
	if chunkBytes <= 0 {
		chunkBytes = remoteZIPChunkBytes
	}
	if err := os.MkdirAll(destDir, 0700); err != nil {
		return nil, err
	}

	var selected []*zip.File
	seen := make(map[string]struct{})
	for _, entry := range rz.Reader.File {
		if err := safeArchiveName(entry.Name); err != nil {
			return nil, err
		}
		if entry.FileInfo().IsDir() || !match(entry.Name) {
			continue
		}
		if entry.Mode()&os.ModeSymlink != 0 || !entry.Mode().IsRegular() {
			return nil, fmt.Errorf("远端归档包含非普通文件：%s", entry.Name)
		}
		key := strings.ToLower(entry.Name)
		if _, dup := seen[key]; dup {
			return nil, fmt.Errorf("远端归档存在大小写冲突条目：%s", entry.Name)
		}
		seen[key] = struct{}{}
		selected = append(selected, entry)
	}
	if len(selected) == 0 {
		return nil, errors.New("远端归档中没有匹配目标的条目")
	}

	results := make([]RemoteExtractedFile, len(selected))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Process large Store entries with parallel range chunks; smaller / Deflate
	// entries run concurrently across the entry worker pool.
	type job struct {
		index int
		entry *zip.File
	}
	jobs := make(chan job)
	var wg sync.WaitGroup
	var firstErr error
	var errMu sync.Mutex
	setErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		errMu.Unlock()
	}

	workerCount := min(workers, len(selected))
	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				if ctx.Err() != nil {
					return
				}
				rec, err := rz.extractOne(ctx, destDir, j.entry, workers, chunkBytes, opts.Progress)
				if err != nil {
					setErr(err)
					return
				}
				results[j.index] = rec
			}
		}()
	}
	for i, entry := range selected {
		select {
		case jobs <- job{index: i, entry: entry}:
		case <-ctx.Done():
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	sort.Slice(results, func(i, j int) bool { return results[i].Name < results[j].Name })
	return results, nil
}

func (rz *RemoteZIP) extractOne(ctx context.Context, destDir string, entry *zip.File, workers int, chunkBytes int64, progress func(string, int64, int64)) (RemoteExtractedFile, error) {
	target := filepath.Join(destDir, filepath.FromSlash(entry.Name))
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return RemoteExtractedFile{}, err
	}
	part := target + ".part"
	defer os.Remove(part)

	size := int64(entry.UncompressedSize64)
	if entry.Method == zip.Store && size > chunkBytes {
		dataOffset, err := entry.DataOffset()
		if err != nil {
			return RemoteExtractedFile{}, err
		}
		if err := rz.downloadStoreParallel(ctx, entry.Name, dataOffset, size, part, workers, chunkBytes, progress); err != nil {
			return RemoteExtractedFile{}, err
		}
		digest, err := hashFileSHA256(part, size)
		if err != nil {
			return RemoteExtractedFile{}, err
		}
		if err := os.Rename(part, target); err != nil {
			return RemoteExtractedFile{}, err
		}
		return RemoteExtractedFile{Name: entry.Name, Path: target, Bytes: size, SHA256: digest}, nil
	}

	rc, err := entry.Open()
	if err != nil {
		return RemoteExtractedFile{}, err
	}
	defer rc.Close()

	f, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return RemoteExtractedFile{}, err
	}
	h := sha256.New()
	var written int64
	buf := make([]byte, 128<<10)
	for {
		if err := ctx.Err(); err != nil {
			f.Close()
			return RemoteExtractedFile{}, err
		}
		n, rerr := rc.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				return RemoteExtractedFile{}, werr
			}
			_, _ = h.Write(buf[:n])
			written += int64(n)
			if progress != nil {
				progress(entry.Name, written, size)
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			f.Close()
			return RemoteExtractedFile{}, rerr
		}
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return RemoteExtractedFile{}, err
	}
	if written != size {
		return RemoteExtractedFile{}, fmt.Errorf("远端条目 %s 大小不符：得到 %d，期望 %d", entry.Name, written, size)
	}
	if err := os.Rename(part, target); err != nil {
		return RemoteExtractedFile{}, err
	}
	return RemoteExtractedFile{
		Name:   entry.Name,
		Path:   target,
		Bytes:  written,
		SHA256: hex.EncodeToString(h.Sum(nil)),
	}, nil
}

func (rz *RemoteZIP) downloadStoreParallel(ctx context.Context, name string, dataOffset, size int64, partPath string, workers int, chunkBytes int64, progress func(string, int64, int64)) error {
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Truncate(size); err != nil {
		return err
	}

	type span struct{ relStart, length int64 }
	var spans []span
	for off := int64(0); off < size; off += chunkBytes {
		spans = append(spans, span{relStart: off, length: min(chunkBytes, size-off)})
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	ch := make(chan span)
	var doneBytes atomic.Int64
	var wg sync.WaitGroup
	var firstErr error
	var errMu sync.Mutex
	setErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		errMu.Unlock()
	}

	nWorkers := min(workers, len(spans))
	for range nWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for sp := range ch {
				if ctx.Err() != nil {
					return
				}
				if err := rz.source.fetchToWriterAt(ctx, dataOffset+sp.relStart, sp.length, f, sp.relStart, func(delta int64) {
					cur := doneBytes.Add(delta)
					if progress != nil {
						progress(name, cur, size)
					}
				}); err != nil {
					setErr(err)
					return
				}
			}
		}()
	}
	for _, sp := range spans {
		select {
		case ch <- sp:
		case <-ctx.Done():
		}
	}
	close(ch)
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return f.Sync()
}

func hashFileSHA256(filename string, expected int64) (string, error) {
	f, err := os.Open(filename)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", err
	}
	if n != expected {
		return "", fmt.Errorf("文件 %s 校验大小不符：%d != %d", path.Base(filename), n, expected)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type remoteRangeReaderAt struct {
	ctx       context.Context
	client    *http.Client
	url       string
	size      int64
	etag      string
	tailStart int64
	tailData  []byte
	requests  atomic.Int64
}

func (r *remoteRangeReaderAt) prefetchTail(ctx context.Context) error {
	length := min(r.size, int64(remoteZIPTailPrefetch))
	start := r.size - length
	buf := make([]byte, length)
	if err := r.fetchRange(ctx, start, buf); err != nil {
		return err
	}
	r.tailStart = start
	r.tailData = buf
	return nil
}

func (r *remoteRangeReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= r.size {
		return 0, io.EOF
	}
	want := len(p)
	if off+int64(want) > r.size {
		want = int(r.size - off)
	}
	if len(r.tailData) > 0 && off >= r.tailStart && off+int64(want) <= r.size {
		copy(p[:want], r.tailData[off-r.tailStart:off-r.tailStart+int64(want)])
		if want < len(p) {
			return want, io.EOF
		}
		return want, nil
	}
	if err := r.fetchRange(r.ctx, off, p[:want]); err != nil {
		return 0, err
	}
	if want < len(p) {
		return want, io.EOF
	}
	return want, nil
}

func (r *remoteRangeReaderAt) fetchRange(ctx context.Context, off int64, dst []byte) error {
	if len(dst) == 0 {
		return nil
	}
	end := off + int64(len(dst)) - 1
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, end))
	if r.etag != "" {
		req.Header.Set("If-Match", r.etag)
	}
	r.requests.Add(1)
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusPreconditionFailed {
		return errors.New("远端归档 ETag 已变化，中止分片读取")
	}
	if resp.StatusCode != http.StatusPartialContent {
		return ErrRangeUnsupported
	}
	_, err = io.ReadFull(resp.Body, dst)
	return err
}

func (r *remoteRangeReaderAt) fetchToWriterAt(ctx context.Context, srcOff, length int64, dst io.WriterAt, dstOff int64, onChunk func(int64)) error {
	end := srcOff + length - 1
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", srcOff, end))
	if r.etag != "" {
		req.Header.Set("If-Match", r.etag)
	}
	r.requests.Add(1)
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusPreconditionFailed {
		return errors.New("远端归档 ETag 已变化，中止分片下载")
	}
	if resp.StatusCode != http.StatusPartialContent {
		return ErrRangeUnsupported
	}
	buf := make([]byte, 128<<10)
	var written int64
	for written < length {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := resp.Body.Read(buf[:min(int64(len(buf)), length-written)])
		if n > 0 {
			if _, werr := dst.WriteAt(buf[:n], dstOff+written); werr != nil {
				return werr
			}
			written += int64(n)
			if onChunk != nil {
				onChunk(int64(n))
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if written != length {
		return fmt.Errorf("远端分片读取截断：%d != %d", written, length)
	}
	return nil
}
