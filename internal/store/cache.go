// Package store implements a verified, resumable, content-addressed download cache.
package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
)

const maxArtifactBytes int64 = 64 << 30

type Artifact struct {
	ID      string   `json:"id" toml:"id"`
	Name    string   `json:"name" toml:"name"`
	Version string   `json:"version,omitempty" toml:"version"`
	URLs    []string `json:"urls" toml:"urls"`
	SHA256  string   `json:"sha256" toml:"sha256"`
	Size    int64    `json:"size" toml:"size"`
}

type Progress struct {
	ID          string `json:"id"`
	Stage       string `json:"stage"`
	Bytes       int64  `json:"bytes"`
	Total       int64  `json:"total"`
	ResumedFrom int64  `json:"resumed_from"`
}

type Result struct {
	Path        string `json:"path"`
	Bytes       int64  `json:"bytes"`
	SHA256      string `json:"sha256"`
	ResumedFrom int64  `json:"resumed_from"`
	Reused      bool   `json:"reused"`
}

type Cache struct {
	Root   string
	Client *http.Client
}

func validateURL(value string) error {
	u, err := url.Parse(value)
	if err != nil {
		return err
	}
	if u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("下载地址缺少主机，或包含不支持的认证 / fragment")
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" {
		if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return errors.New("下载源必须使用 HTTPS（本地回环测试地址除外）")
}

func (a Artifact) Validate() error {
	hash, err := hex.DecodeString(a.SHA256)
	if err != nil || len(hash) != sha256.Size {
		return errors.New("配方必须提供完整的 SHA-256 校验值")
	}
	if len(a.URLs) == 0 {
		return errors.New("配方没有下载源")
	}
	if a.Size < 0 || a.Size > maxArtifactBytes {
		return errors.New("配方文件大小超出 0 至 64 GiB 范围")
	}
	for _, u := range a.URLs {
		if err := validateURL(u); err != nil {
			return err
		}
	}
	return nil
}

// New honors the standard proxy environment unless an explicit proxy is supplied.
func New(root, proxy string) (*Cache, error) {
	if root == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return nil, err
		}
		root = filepath.Join(base, "sinapis", "downloads")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, DisableCompression: true,
		DialContext: (&net.Dialer{Timeout: 20 * time.Second}).DialContext, TLSHandshakeTimeout: 15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 90 * time.Second, MaxIdleConnsPerHost: 2}
	if proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil {
			return nil, fmt.Errorf("解析代理：%w", err)
		}
		if u.Host == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h") {
			return nil, errors.New("代理应为 http、https、socks5 或 socks5h 地址")
		}
		transport.Proxy = http.ProxyURL(u)
	}
	client := &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("下载重定向过多")
		}
		if err := validateURL(req.URL.String()); err != nil {
			return err
		}
		if len(via) > 0 && via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("拒绝将 HTTPS 下载重定向到明文 HTTP")
		}
		return nil
	}}
	return &Cache{Root: abs, Client: client}, nil
}

func (c *Cache) Close() { c.Client.CloseIdleConnections() }

func (c *Cache) Path(hash string) (string, error) {
	raw, err := hex.DecodeString(hash)
	if err != nil || len(raw) != 32 {
		return "", errors.New("无效的 SHA-256")
	}
	hash = strings.ToLower(hash)
	return filepath.Join(c.Root, "sha256", hash[:2], hash[2:]), nil
}

type partial struct {
	SHA256       string `json:"sha256"`
	URL          string `json:"url"`
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"last_modified,omitempty"`
	Total        int64  `json:"total"`
	Invalid      bool   `json:"invalid,omitempty"`
}

func writeMetadata(path string, m partial) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".sinapis-meta-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(name, path)
}

func readMetadata(path string) (partial, error) {
	var m partial
	f, err := os.Open(path)
	if err != nil {
		return m, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(data, &m)
}

func regular(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("缓存条目不是普通文件：%s", path)
	}
	return nil
}

func (c *Cache) Fetch(ctx context.Context, a Artifact, update func(Progress)) (Result, error) {
	var result Result
	if err := a.Validate(); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	a.SHA256 = strings.ToLower(a.SHA256)
	path, _ := c.Path(a.SHA256)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return result, err
	}
	lock, err := filelock.Acquire(path + ".lock")
	if err != nil {
		return result, err
	}
	defer lock.Close()
	notify := func(stage string, n, total, resumed int64) {
		if update != nil {
			update(Progress{ID: a.ID, Stage: stage, Bytes: n, Total: total, ResumedFrom: resumed})
		}
	}
	if err := regular(path); err == nil {
		f, err := os.Open(path)
		if err != nil {
			return result, err
		}
		defer f.Close()
		n, hash, err := verify(ctx, f, func(n, total int64) { notify("verify", n, total, 0) })
		if err != nil {
			return result, err
		}
		if hash != a.SHA256 || (a.Size > 0 && n != a.Size) {
			return result, errors.New("已提交的缓存文件校验失败；请清理该条目后重试")
		}
		notify("complete", n, n, 0)
		return Result{Path: path, Bytes: n, SHA256: hash, Reused: true}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	partPath, metaPath := path+".part", path+".json"
	if err := regular(partPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return result, err
	}
	defer f.Close()
	meta, metaErr := readMetadata(metaPath)
	stat, err := f.Stat()
	if err != nil {
		return result, err
	}
	if stat.Size() > 0 && (metaErr != nil || meta.SHA256 != a.SHA256) {
		return result, errors.New("部分下载缺少匹配的元信息，未修改已有文件；请清理该条目后重试")
	}
	if metaErr != nil && !errors.Is(metaErr, os.ErrNotExist) && stat.Size() == 0 {
		return result, metaErr
	}
	if meta.Invalid {
		if err := f.Truncate(0); err != nil {
			return result, err
		}
		meta = partial{SHA256: a.SHA256}
	}
	initial, _ := f.Seek(0, io.SeekEnd)
	effectiveResume := initial
	downloadNotify := func(stage string, n, total, resumed int64) {
		effectiveResume = resumed
		notify(stage, n, total, resumed)
	}
	var failures []error
	for _, source := range a.URLs {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		err = c.transfer(ctx, f, metaPath, a, source, &meta, effectiveResume, downloadNotify)
		if err == nil {
			n, hash, checkErr := verify(ctx, f, func(n, total int64) { notify("verify", n, total, effectiveResume) })
			if checkErr != nil {
				return result, checkErr
			}
			if hash != a.SHA256 || (a.Size > 0 && n != a.Size) {
				meta.Invalid = true
				_ = writeMetadata(metaPath, meta)
				err = fmt.Errorf("SHA-256 校验失败：期望 %s，实际 %s", a.SHA256, hash)
			} else {
				if err := f.Sync(); err != nil {
					return result, err
				}
				if err := f.Close(); err != nil {
					return result, err
				}
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					return result, errors.New("提交缓存时目标已存在，未覆盖")
				}
				if err := os.Rename(partPath, path); err != nil {
					return result, err
				}
				_ = os.Remove(metaPath)
				notify("complete", n, n, effectiveResume)
				return Result{Path: path, Bytes: n, SHA256: hash, ResumedFrom: effectiveResume}, nil
			}
		}
		failures = append(failures, err)
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
	}
	return result, errors.Join(failures...)
}

func verify(ctx context.Context, f *os.File, notify func(int64, int64)) (int64, string, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, "", err
	}
	info, err := f.Stat()
	if err != nil {
		return 0, "", err
	}
	h := sha256.New()
	buffer := make([]byte, 64<<10)
	var n int64
	var last time.Time
	for {
		if err := ctx.Err(); err != nil {
			return n, "", err
		}
		count, err := f.Read(buffer)
		if count > 0 {
			h.Write(buffer[:count])
			n += int64(count)
		}
		if notify != nil && (time.Since(last) >= 100*time.Millisecond || err == io.EOF) {
			notify(n, info.Size())
			last = time.Now()
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return n, "", err
		}
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}
