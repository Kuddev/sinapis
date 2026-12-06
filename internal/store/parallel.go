package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type rangeChunk struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

var errRangeIgnored = errors.New("download source stopped supporting ranges")

func entityValidator(m partial) string {
	if m.ETag != "" && !strings.HasPrefix(m.ETag, "W/") {
		return m.ETag
	}
	if _, err := http.ParseTime(m.LastModified); err == nil {
		return m.LastModified
	}
	return ""
}

// Parallel batches keep at most Connections chunks on disk. The main .part is
// always a contiguous prefix, so switching back to one connection remains safe.
// Completed chunks have receipts and survive cancellation; partial chunks retry.
func (c *Cache) transfer(ctx context.Context, f *os.File, disk *cacheFiles, a Artifact, source string, m *partial, resumed *int64, notify func(string, int64, int64, int64)) error {
	if c.Connections > 1 && !m.Invalid {
		if handled, err := c.transferParallel(ctx, f, disk, a, source, m, resumed, notify); handled || err != nil {
			return err
		}
	}
	if len(m.Chunks) > 0 {
		if err := disk.RemoveAll(disk.name + ".chunks"); err != nil {
			return err
		}
		m.Chunks = nil
		if err := disk.writeMetadata(*m); err != nil {
			return err
		}
	}
	return c.transferSequential(ctx, f, disk, a, source, m, resumed, notify)
}

func (c *Cache) transferParallel(ctx context.Context, f *os.File, disk *cacheFiles, a Artifact, source string, m *partial, resumed *int64, notify func(string, int64, int64, int64)) (bool, error) {
	chunkBytes := c.chunkBytes
	if chunkBytes == 0 {
		chunkBytes = 8 << 20
	}
	if a.Size > 0 && a.Size <= chunkBytes {
		return false, nil
	}
	offset, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return true, err
	}
	if m.URL != "" && m.URL != source {
		return false, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return true, err
	}
	req.Header.Set("Range", "bytes=0-0")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := c.Client.Do(req)
	if err != nil {
		return true, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusMethodNotAllowed {
		return false, nil
	}
	if resp.StatusCode != http.StatusPartialContent {
		return true, fmt.Errorf("download range probe returned HTTP %d", resp.StatusCode)
	}
	start, end, total, err := parseRange(resp.Header.Get("Content-Range"))
	if err != nil || start != 0 || end != 0 || (a.Size > 0 && a.Size != total) {
		return true, errors.New("download range probe returned an invalid size or interval")
	}
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, 2))
	if err != nil || n != 1 {
		return true, errors.New("download range probe returned an invalid body")
	}
	resp.Body.Close()
	current := partial{URL: source, SHA256: a.SHA256, ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified"), Total: total}
	validator := entityValidator(current)
	if validator == "" || total <= chunkBytes {
		return false, nil
	}
	if offset > total {
		return true, errors.New("download partial exceeds the source size")
	}
	if offset > 0 || len(m.Chunks) > 0 {
		if entityValidator(*m) != validator || m.Total != total {
			m.Invalid = true
			if err = disk.writeMetadata(*m); err != nil {
				return true, err
			}
			return true, errors.New("下载来源已更新，重试将重新下载")
		}
	}
	current.Chunks = m.Chunks
	*m = current
	if m.Chunks == nil {
		m.Chunks = map[int64]rangeChunk{}
	}
	if len(m.Chunks) > 8 {
		return true, errors.New("invalid download chunk checkpoint")
	}
	if err = disk.writeMetadata(*m); err != nil {
		return true, err
	}
	directory := disk.name + ".chunks"
	if err = disk.Mkdir(directory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return true, err
	}
	info, err := disk.Lstat(directory)
	if err != nil || !info.IsDir() {
		return true, errors.New("download chunks path is not a regular directory")
	}
	chunks, err := disk.OpenRoot(directory)
	if err != nil {
		return true, err
	}
	defer chunks.Close()
	limiter := &downloadLimiter{bytesPerSecond: c.LimitBytesPerSecond}
	for offset < total {
		if err = ctx.Err(); err != nil {
			return true, err
		}
		// A crash after appending a chunk may leave its now-redundant receipt.
		for begin := range m.Chunks {
			if begin < offset {
				delete(m.Chunks, begin)
				_ = chunks.Remove(strconv.FormatInt(begin, 10))
			}
		}
		batch, cancel := context.WithCancel(ctx)
		var wg sync.WaitGroup
		var mu sync.Mutex
		var failure error
		var received int64
		var last time.Time
		var starts []int64
		cursor := offset
		for worker := 0; worker < c.Connections && cursor < total; worker++ {
			begin := cursor
			size := min(chunkBytes-begin%chunkBytes, total-begin)
			starts = append(starts, begin)
			cursor += size
			mu.Lock()
			cached, have := m.Chunks[begin]
			mu.Unlock()
			wg.Add(1)
			go func() {
				defer wg.Done()
				update := func(delta int64) {
					mu.Lock()
					defer mu.Unlock()
					received += delta
					if time.Since(last) >= 100*time.Millisecond {
						notify("download", offset+received, total, *resumed)
						last = time.Now()
					}
				}
				result, fetchErr := c.fetchChunk(batch, chunks, source, validator, total, begin, size, cached, have, limiter, update)
				mu.Lock()
				defer mu.Unlock()
				if fetchErr == nil {
					m.Chunks[begin] = result
					fetchErr = disk.writeMetadata(*m)
				}
				if fetchErr != nil && failure == nil {
					failure = fetchErr
					cancel()
				}
			}()
		}
		wg.Wait()
		cancel()
		if failure != nil {
			if errors.Is(failure, errRangeIgnored) {
				m.Invalid = true
				return false, disk.writeMetadata(*m)
			}
			return true, failure
		}
		for _, begin := range starts {
			piece := m.Chunks[begin]
			name := strconv.FormatInt(begin, 10)
			r, err := chunks.Open(name)
			if err != nil {
				return true, err
			}
			n, err := io.CopyBuffer(f, io.LimitReader(r, piece.Bytes), make([]byte, 64<<10))
			r.Close()
			if err != nil {
				return true, err
			}
			if n != piece.Bytes {
				return true, io.ErrUnexpectedEOF
			}
			if err = f.Sync(); err != nil {
				return true, err
			}
			offset += n
			delete(m.Chunks, begin)
			if err = disk.writeMetadata(*m); err != nil {
				return true, err
			}
			if err = chunks.Remove(name); err != nil {
				return true, err
			}
		}
		notify("download", offset, total, *resumed)
	}
	chunks.Close()
	if err = disk.RemoveAll(directory); err != nil {
		return true, err
	}
	return true, nil
}

func (c *Cache) fetchChunk(ctx context.Context, root *os.Root, source, validator string, total, begin, size int64, cached rangeChunk, have bool, limiter *downloadLimiter, update func(int64)) (rangeChunk, error) {
	name := strconv.FormatInt(begin, 10)
	if info, err := root.Lstat(name); err == nil {
		if !info.Mode().IsRegular() {
			return rangeChunk{}, errors.New("download chunk is not a regular file")
		}
		if have && cached.Bytes == size && info.Size() == size {
			f, err := root.Open(name)
			if err != nil {
				return rangeChunk{}, err
			}
			n, hash, err := verify(ctx, f, nil)
			f.Close()
			if err != nil {
				return rangeChunk{}, err
			}
			if n == size && hash == cached.SHA256 {
				update(size)
				return cached, nil
			}
		}
		if err = root.Remove(name); err != nil {
			return rangeChunk{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return rangeChunk{}, err
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(time.Duration(attempt) * 250 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return rangeChunk{}, ctx.Err()
			case <-timer.C:
			}
		}
		var received int64
		result, err := c.fetchChunkOnce(ctx, root, source, validator, total, begin, size, limiter, func(n int64) { received += n; update(n) })
		if err == nil {
			return result, nil
		}
		update(-received)
		lastErr = err
		if errors.Is(err, errRangeIgnored) || ctx.Err() != nil {
			return rangeChunk{}, err
		}
	}
	return rangeChunk{}, fmt.Errorf("下载分块 %d 失败（已重试）：%w", begin, lastErr)
}

func (c *Cache) fetchChunkOnce(ctx context.Context, root *os.Root, source, validator string, total, begin, size int64, limiter *downloadLimiter, update func(int64)) (rangeChunk, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return rangeChunk{}, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", begin, begin+size-1))
	req.Header.Set("If-Range", validator)
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := c.Client.Do(req)
	if err != nil {
		return rangeChunk{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return rangeChunk{}, errRangeIgnored
	}
	if resp.StatusCode != http.StatusPartialContent {
		return rangeChunk{}, fmt.Errorf("range request returned HTTP %d", resp.StatusCode)
	}
	first, last, length, err := parseRange(resp.Header.Get("Content-Range"))
	current := partial{ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified")}
	if err != nil || first != begin || last != begin+size-1 || length != total || entityValidator(current) != validator || (resp.ContentLength >= 0 && resp.ContentLength != size) {
		return rangeChunk{}, errors.New("分块区间或来源版本不符")
	}
	name := strconv.FormatInt(begin, 10)
	if info, err := root.Lstat(name + ".part"); err == nil && !info.Mode().IsRegular() {
		return rangeChunk{}, errors.New("partial chunk is not a regular file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return rangeChunk{}, err
	}
	f, err := root.OpenFile(name+".part", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return rangeChunk{}, err
	}
	defer f.Close()
	defer root.Remove(name + ".part")
	hash := sha256.New()
	w := chunkWriter{ctx: ctx, out: io.MultiWriter(f, hash), limiter: limiter, update: update}
	n, err := io.CopyBuffer(&w, io.LimitReader(resp.Body, size+1), make([]byte, 64<<10))
	if err != nil {
		return rangeChunk{}, err
	}
	if n != size {
		return rangeChunk{}, io.ErrUnexpectedEOF
	}
	if err = f.Sync(); err != nil {
		return rangeChunk{}, err
	}
	if err = f.Close(); err != nil {
		return rangeChunk{}, err
	}
	if err = root.Rename(name+".part", name); err != nil {
		return rangeChunk{}, err
	}
	return rangeChunk{Bytes: size, SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

type chunkWriter struct {
	ctx     context.Context
	out     io.Writer
	limiter *downloadLimiter
	update  func(int64)
}

func (w *chunkWriter) Write(p []byte) (int, error) {
	if err := w.limiter.wait(w.ctx, len(p)); err != nil {
		return 0, err
	}
	n, err := w.out.Write(p)
	w.update(int64(n))
	return n, err
}

type downloadLimiter struct {
	mu             sync.Mutex
	next           time.Time
	bytesPerSecond int64
}

func (l *downloadLimiter) wait(ctx context.Context, n int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.bytesPerSecond <= 0 {
		return nil
	}
	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	delay := time.Until(l.next)
	l.next = l.next.Add(time.Duration(int64(n) * int64(time.Second) / l.bytesPerSecond))
	l.mu.Unlock()
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
