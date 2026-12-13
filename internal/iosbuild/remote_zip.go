package iosbuild

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/Kuddev/sinapis/internal/rangezip"
)

// ErrRangeUnsupported indicates the remote HTTP endpoint does not advertise
// byte-range downloads; callers should fall back to full archive fetch.
var ErrRangeUnsupported = rangezip.ErrRangeUnsupported

const (
	remoteZIPChunkBytes = 4 << 20 // 4 MiB parallel range chunk for Store entries
	remoteZIPMaxWorkers = 8
)

// RemoteZIP reads a remote IPSW / CloudOS ZIP64 archive over HTTP Range without
// downloading the entire 10+ GiB archive to disk. Works identically on Windows and Linux.
type RemoteZIP struct {
	URL    string
	Size   int64
	ETag   string
	Reader *zip.Reader
	source *rangezip.Source
}

// CloudOSMergeMatcher selects only the CloudOS IPSW entries actually consumed
// by MergeRestoreTree and inspectTree, skipping multi-gigabyte unused rootfs
// payloads (*.dmg.aea) for both local archives and HTTP Range extraction.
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
	// ResumeDir is a private, caller-locked sibling of the output tree.
	// With a strong ETag, retain contiguous Store prefixes across retries.
	ResumeDir string
	// CheckSpace receives the additional bytes needed before starting workers.
	// Only existing prefixes bound to this archive and strong ETag count.
	CheckSpace func(uint64) error
	// Progress is serialized. Counts are cumulative uncompressed bytes
	// across the selection, including concurrently written entries.
	Progress func(entry string, done, total int64)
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
	src, err := rangezip.Open(ctx, client, rawURL, false)
	if err != nil {
		return nil, err
	}
	zr, err := src.Archive()
	if err != nil {
		return nil, fmt.Errorf("解析远端 ZIP 目录失败：%w", err)
	}
	return &RemoteZIP{
		URL:    rawURL,
		Size:   src.Size(),
		ETag:   src.ETag(),
		Reader: zr,
		source: src,
	}, nil
}

// RangeRequests returns the number of HTTP Range GET calls performed so far.
func (rz *RemoteZIP) RangeRequests() int64 { return rz.source.Requests() }

// CanResume reports whether If-Match can pin subsequent requests to this ZIP.
func (rz *RemoteZIP) CanResume() bool {
	return rz.source.CanResume()
}

// Inspect validates product/board metadata directly against the remote ZIP
// without downloading the full IPSW.
func (rz *RemoteZIP) Inspect(expectedProduct, expectedBoard string) (FirmwareInfo, error) {
	return inspectArchive(rz.Reader, rz.Size, expectedProduct, expectedBoard, nil)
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

	// Bind header, entry and descriptor reads to this extraction. The
	// central directory normally fits in the already cached archive tail.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	src := rz.source.WithContext(ctx)
	archive, err := src.Archive()
	if err != nil {
		return nil, err
	}
	var selected []*zip.File
	var expanded uint64
	seen := make(map[string]struct{})
	for _, entry := range archive.File {
		if err := safeArchiveName(entry.Name); err != nil {
			return nil, err
		}
		if entry.FileInfo().IsDir() || !match(entry.Name) {
			continue
		}
		if entry.Mode()&os.ModeSymlink != 0 || !entry.Mode().IsRegular() {
			return nil, fmt.Errorf("远端归档包含非普通文件：%s", entry.Name)
		}
		if entry.Flags&1 != 0 || entry.CompressedSize64 > uint64(src.Size()) ||
			entry.Method == zip.Store && entry.CompressedSize64 != entry.UncompressedSize64 {
			return nil, zip.ErrFormat
		}
		if entry.UncompressedSize64 > 128<<30-expanded || len(selected) >= 65536 {
			return nil, errors.New("远端固件解包大小或条目数超限")
		}
		expanded += entry.UncompressedSize64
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
	var resume *os.Root
	if opts.ResumeDir != "" && rz.CanResume() {
		resume, err = openResumeDir(opts.ResumeDir)
		if err != nil {
			return nil, err
		}
		defer resume.Close()
		// Start the large system images first. Small adjacent components
		// retain archive order so they still share the range windows.
		sort.SliceStable(selected, func(i, j int) bool {
			a, b := selected[i].CompressedSize64, selected[j].CompressedSize64
			return a > uint64(chunkBytes) && a > b
		})
	}

	var prefixes map[*zip.File]*storedPrefix
	if opts.CheckSpace != nil {
		remaining := expanded
		if resume != nil {
			prefixes = make(map[*zip.File]*storedPrefix)
			for _, entry := range selected {
				if entry.Method != zip.Store || entry.UncompressedSize64 <= uint64(chunkBytes) {
					continue
				}
				prefix, err := rz.storedPrefix(resume, entry)
				if err != nil {
					return nil, err
				}
				prefixes[entry] = prefix
				if prefix.info != nil {
					remaining -= uint64(prefix.info.Size())
				}
			}
		}
		if err := opts.CheckSpace(remaining); err != nil {
			return nil, err
		}
	}
	results := make([]RemoteExtractedFile, len(selected))
	var progress func(string, int64)
	if opts.Progress != nil {
		var progressMu sync.Mutex
		var done int64
		progress = func(name string, delta int64) {
			progressMu.Lock()
			defer progressMu.Unlock()
			done += delta
			opts.Progress(name, done, int64(expanded))
		}
	}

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
	// Firmware bundles put dozens of tiny headers and components next to
	// each other. Only bulk extraction benefits from speculative reads.
	if len(selected) >= 16 && src.Size() >= 64<<20 {
		src.EnableWindows(workerCount)
	}
	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 128<<10)
			for j := range jobs {
				if ctx.Err() != nil {
					return
				}
				var rec RemoteExtractedFile
				var err error
				if resume != nil && j.entry.Method == zip.Store && j.entry.UncompressedSize64 > uint64(chunkBytes) {
					rec, err = rz.resumeStored(ctx, resume, j.entry, prefixes[j.entry], buf, progress)
				} else {
					rec, err = rz.extractOne(ctx, destDir, j.entry, workers/workerCount, chunkBytes, buf, progress)
				}
				if err != nil {
					setErr(err)
					return
				}
				results[j.index] = rec
			}
		}()
	}
dispatch:
	for i, entry := range selected {
		select {
		case jobs <- job{index: i, entry: entry}:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Keep completed images beside their partial siblings until every
	// entry succeeds. A failed request must not cost another system image.
	if resume != nil {
		for i, rec := range results {
			target := filepath.Join(destDir, filepath.FromSlash(rec.Name))
			if rec.Path == target {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return nil, err
			}
			if err := os.Rename(rec.Path, target); err != nil {
				return nil, err
			}
			results[i].Path = target
		}
	}
	sort.Slice(results, func(i, j int) bool { return results[i].Name < results[j].Name })
	return results, nil
}

func (rz *RemoteZIP) extractOne(ctx context.Context, destDir string, entry *zip.File, workers int, chunkBytes int64, buf []byte, progress func(string, int64)) (RemoteExtractedFile, error) {
	target := filepath.Join(destDir, filepath.FromSlash(entry.Name))
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return RemoteExtractedFile{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".sinapis-*.part")
	if err != nil {
		return RemoteExtractedFile{}, err
	}
	part := tmp.Name()
	defer os.Remove(part)
	defer tmp.Close()

	size := int64(entry.UncompressedSize64)
	var digest string
	// With a single worker, stream and hash once instead of fragmenting
	// the request and reading the whole file back for verification.
	if entry.Method == zip.Store && size > chunkBytes && workers > 1 {
		dataOffset, err := entry.DataOffset()
		if err != nil {
			return RemoteExtractedFile{}, err
		}
		if err := rz.downloadStoreParallel(ctx, entry.Name, dataOffset, size, tmp, workers, chunkBytes, progress); err != nil {
			return RemoteExtractedFile{}, err
		}
		digest, err = hashStoredEntry(ctx, tmp, entry, buf)
		if err != nil {
			return RemoteExtractedFile{}, err
		}
	} else {
		digest, err = extractStream(ctx, entry, tmp, buf, progress)
		if err != nil {
			return RemoteExtractedFile{}, err
		}
	}
	if err := errors.Join(tmp.Sync(), tmp.Close()); err != nil {
		return RemoteExtractedFile{}, err
	}
	if err := ctx.Err(); err != nil {
		return RemoteExtractedFile{}, err
	}
	if err := os.Rename(part, target); err != nil {
		return RemoteExtractedFile{}, err
	}
	return RemoteExtractedFile{Name: entry.Name, Path: target, Bytes: size, SHA256: digest}, nil
}

func extractStream(ctx context.Context, entry *zip.File, f *os.File, buf []byte, progress func(string, int64)) (string, error) {
	rc, err := entry.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()
	size := int64(entry.UncompressedSize64)
	h := sha256.New()
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, rerr := rc.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return "", werr
			}
			_, _ = h.Write(buf[:n])
			written += int64(n)
			if progress != nil {
				progress(entry.Name, int64(n))
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	if written != size {
		return "", fmt.Errorf("远端条目 %s 大小不符：得到 %d，期望 %d", entry.Name, written, size)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (rz *RemoteZIP) downloadStoreParallel(ctx context.Context, name string, dataOffset, size int64, f *os.File, workers int, chunkBytes int64, progress func(string, int64)) error {
	if dataOffset < 0 || dataOffset > rz.Size-size {
		return zip.ErrFormat
	}
	if err := f.Truncate(size); err != nil {
		return err
	}

	type span struct{ relStart, length int64 }
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	ch := make(chan span)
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

	nWorkers := min(int64(workers), (size-1)/chunkBytes+1)
	for range nWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for sp := range ch {
				if ctx.Err() != nil {
					return
				}
				if err := rz.source.FetchToWriter(ctx, dataOffset+sp.relStart, sp.length, io.NewOffsetWriter(f, sp.relStart), func(delta int64) {
					if progress != nil {
						progress(name, delta)
					}
				}); err != nil {
					setErr(err)
					return
				}
			}
		}()
	}
dispatch:
	for off := int64(0); off < size; off += chunkBytes {
		select {
		case ch <- span{relStart: off, length: min(chunkBytes, size-off)}:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(ch)
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func hashStoredEntry(ctx context.Context, f *os.File, entry *zip.File, buf []byte) (string, error) {
	// WriteAt leaves the sequential file offset at zero. Reuse this pass
	// to validate the CRC bypassed by direct parallel range downloads.
	h := sha256.New()
	crc := crc32.NewIEEE()
	n, err := copyFirmware(ctx, io.MultiWriter(h, crc), f, buf)
	if err != nil {
		return "", err
	}
	if uint64(n) != entry.UncompressedSize64 || crc.Sum32() != entry.CRC32 {
		return "", zip.ErrChecksum
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
