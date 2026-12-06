package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var contentRange = regexp.MustCompile(`^bytes ([0-9]+)-([0-9]+)/([0-9]+)$`)

func parseRange(value string) (start, end, total int64, err error) {
	match := contentRange.FindStringSubmatch(value)
	if match == nil {
		return 0, 0, 0, errors.New("续传响应缺少有效的 Content-Range")
	}
	start, err = strconv.ParseInt(match[1], 10, 64)
	if err != nil {
		return
	}
	end, err = strconv.ParseInt(match[2], 10, 64)
	if err != nil {
		return
	}
	total, err = strconv.ParseInt(match[3], 10, 64)
	if err != nil {
		return
	}
	if start < 0 || end < start || total <= end || total > maxArtifactBytes {
		err = errors.New("Content-Range 数值无效")
	}
	return
}

func (c *Cache) transferSequential(ctx context.Context, f *os.File, disk *cacheFiles, a Artifact, source string, m *partial, resumed *int64, notify func(string, int64, int64, int64)) error {
	limiter := &downloadLimiter{bytesPerSecond: c.LimitBytesPerSecond}
	for range 1024 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if m.Invalid || (m.URL != "" && m.URL != source) {
			if err := f.Truncate(0); err != nil {
				return err
			}
			*m = partial{SHA256: a.SHA256}
			*resumed = 0
		}
		offset, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			return err
		}
		if (m.Total > 0 && offset == m.Total) || (a.Size > 0 && offset == a.Size) {
			return nil
		}
		if offset > maxArtifactBytes || (a.Size > 0 && offset > a.Size) {
			return errors.New("部分文件大小超过配方声明")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept-Encoding", "identity")
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
			if m.URL == source {
				if m.ETag != "" && !strings.HasPrefix(m.ETag, "W/") {
					req.Header.Set("If-Range", m.ETag)
				} else if m.LastModified != "" {
					req.Header.Set("If-Range", m.LastModified)
				}
			}
		}
		resp, err := c.Client.Do(req)
		if err != nil {
			return fmt.Errorf("连接下载源：%w", err)
		}
		length, total := resp.ContentLength, resp.ContentLength
		switch resp.StatusCode {
		case http.StatusOK:
			if a.Size > 0 && total >= 0 && total != a.Size {
				resp.Body.Close()
				return errors.New("下载大小与配方不符")
			}
			if err := f.Truncate(0); err != nil {
				resp.Body.Close()
				return err
			}
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				resp.Body.Close()
				return err
			}
			offset = 0
			*resumed = 0
		case http.StatusPartialContent:
			begin, end, size, err := parseRange(resp.Header.Get("Content-Range"))
			if err != nil || begin != offset {
				resp.Body.Close()
				return errors.New("服务器返回了不匹配的续传区间，未追加内容")
			}
			if (length >= 0 && length != end-begin+1) || (a.Size > 0 && a.Size != size) {
				resp.Body.Close()
				return errors.New("续传区间长度与配方或响应不符")
			}
			responseIdentity := partial{ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified")}
			unboundSource := a.SHA256 == "" && offset > 0 && (entityValidator(*m) == "" || entityValidator(*m) != entityValidator(responseIdentity))
			if m.URL == source && (changedValidator(*m, resp.Header) || unboundSource) {
				resp.Body.Close()
				m.Invalid = true
				if err := disk.writeMetadata(*m); err != nil {
					return err
				}
				return errors.New("续传期间源文件版本改变，未追加内容；重试将重新下载")
			}
			length, total = end-begin+1, size
		case http.StatusRequestedRangeNotSatisfiable:
			resp.Body.Close()
			if a.SHA256 == "" {
				// 416 不能证明旧片段完整；只有独立期望哈希能验证这个分支。
				// 来源实体可能已变短，下一次从头取，绝不发布旧实体的前缀。
				m.Invalid = true
				if err := disk.writeMetadata(*m); err != nil {
					return err
				}
				return errors.New("下载源拒绝续传；部分固件尚未提交，重试将重新下载")
			}
			size, err := unsatisfiedRangeSize(resp.Header.Get("Content-Range"))
			if err != nil || offset == 0 || size != offset || (a.Size > 0 && size != a.Size) {
				return errors.New("服务器拒绝续传，部分文件与源文件长度不符")
			}
			// Only the caller's SHA-256 verification can publish this partial.
			return nil
		default:
			resp.Body.Close()
			return fmt.Errorf("下载源返回 HTTP %d", resp.StatusCode)
		}
		if total < 0 && a.Size > 0 {
			total = a.Size
		}
		if total > maxArtifactBytes {
			resp.Body.Close()
			return errors.New("下载大小超过 64 GiB 上限")
		}
		*m = partial{SHA256: a.SHA256, URL: source, ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified"), Total: total}
		if err := disk.writeMetadata(*m); err != nil {
			resp.Body.Close()
			return err
		}
		notify("download", offset, total, *resumed)
		writer := &trackingWriter{file: f, offset: offset, total: total, resumed: *resumed, notify: notify}
		limit := maxArtifactBytes - offset
		if total >= 0 {
			limit = min(limit, total-offset)
		}
		if length >= 0 {
			limit = min(limit, length)
		}
		n, copyErr := io.CopyBuffer(&chunkWriter{ctx: ctx, out: writer, limiter: limiter, update: func(int64) {}}, io.LimitReader(resp.Body, limit+1), make([]byte, 64<<10))
		closeErr := resp.Body.Close()
		syncErr := f.Sync()
		if n > limit {
			m.Invalid = true
			_ = disk.writeMetadata(*m)
			return errors.New("下载内容超过响应声明长度")
		}
		if copyErr != nil {
			return fmt.Errorf("下载中断（可继续）：%w", copyErr)
		}
		if closeErr != nil {
			return closeErr
		}
		if syncErr != nil {
			return syncErr
		}
		if length >= 0 && n != length {
			return fmt.Errorf("下载中断（可继续）：%w", io.ErrUnexpectedEOF)
		}
		written := offset + n
		notify("download", written, total, *resumed)
		if total < 0 || written == total {
			return nil
		}
		if written > total {
			return errors.New("下载内容超过总长度")
		}
		if n == 0 {
			return io.ErrUnexpectedEOF
		}
	}
	return errors.New("下载源分段过多；已保留部分文件，可继续")
}

type trackingWriter struct {
	file                   *os.File
	offset, total, resumed int64
	last                   time.Time
	notify                 func(string, int64, int64, int64)
}

func (w *trackingWriter) Write(p []byte) (int, error) {
	n, err := w.file.Write(p)
	w.offset += int64(n)
	if time.Since(w.last) >= 100*time.Millisecond {
		w.notify("download", w.offset, w.total, w.resumed)
		w.last = time.Now()
	}
	return n, err
}

func changedValidator(previous partial, header http.Header) bool {
	if previous.ETag != "" && !strings.HasPrefix(previous.ETag, "W/") {
		next := header.Get("ETag")
		return next != "" && next != previous.ETag
	}
	if previous.LastModified != "" {
		next := header.Get("Last-Modified")
		return next != "" && next != previous.LastModified
	}
	return false
}

func unsatisfiedRangeSize(value string) (int64, error) {
	if !strings.HasPrefix(value, "bytes */") {
		return 0, errors.New("无效的 416 Content-Range")
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(value, "bytes */"), 10, 64)
	if err != nil || n < 0 || n > maxArtifactBytes {
		return 0, errors.New("无效的 416 总长度")
	}
	return n, nil
}
