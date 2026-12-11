// Package workflow is shared by the desktop and CLI entry points.
package workflow

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
)

type Guest interface {
	Upload(context.Context, string, io.Reader, int64) error
	RPC(context.Context, string, any) (json.RawMessage, error)
}

type Result struct {
	App               ipa.Info `json:"app"`
	Installed         bool     `json:"installed"`
	Launched          bool     `json:"launched"`
	PID               int      `json:"pid"`
	FrontmostVerified bool     `json:"frontmost_verified"`
	Warning           string   `json:"warning,omitempty"`
}

// Update calls are serialized and finish before Install returns. Upload updates
// may originate on the HTTP writer. A negative progress means a named phase.
type Update func(stage string, progress float32)

func Install(ctx context.Context, client Guest, path string, launch bool, update Update) (Result, error) {
	var result Result
	notify := func(stage string, progress float32) {
		if update != nil {
			update(stage, progress)
		}
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	notify("检查 IPA", -1)
	f, err := os.Open(path)
	if err != nil {
		return result, err
	}
	defer f.Close()
	s, err := f.Stat()
	if err != nil {
		return result, err
	}
	if !s.Mode().IsRegular() {
		return result, fmt.Errorf("IPA 必须是普通文件")
	}
	result.App, err = ipa.Read(f, s.Size())
	result.App.File = s.Name()
	if err != nil {
		return result, err
	}
	if !result.App.CodeSigned {
		return result, ipa.ErrUnsigned
	}
	if err := checkMinimumIOS(ctx, client, result.App.MinimumOS); err != nil {
		return result, err
	}
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return result, err
	}
	guestPath := "/var/root/Library/Caches/sinapis-" + hex.EncodeToString(suffix[:]) + ".ipa"
	reader := &progressReader{reader: f, total: s.Size(), update: notify}
	notify("上传 IPA", 0)
	uploadErr := client.Upload(ctx, guestPath, reader, s.Size())
	reader.stop()
	if err := uploadErr; err != nil {
		return result, fmt.Errorf("上传 IPA：%w", err)
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	notify("在 iOS 客体中安装", -1)
	data, err := client.RPC(ctx, "apps.install", map[string]string{"path": guestPath})
	if err != nil {
		return result, fmt.Errorf("安装 IPA：%w", err)
	}
	installed, err := guest.DecodeInstall(data)
	if err != nil {
		return result, fmt.Errorf("确认安装结果：%w", err)
	}
	if installed.BundleID != result.App.BundleID {
		return result, fmt.Errorf("客体返回的安装应用 %q 与所选 IPA %q 不符；请检查设备中的应用列表", installed.BundleID, result.App.BundleID)
	}
	result.Installed = true
	if !launch {
		return result, nil
	}
	if err := ctx.Err(); err != nil {
		return result, fmt.Errorf("应用已安装，启动前取消：%w", err)
	}
	notify("启动应用", -1)
	data, err = client.RPC(ctx, "apps.launch", map[string]string{"bundle_id": result.App.BundleID})
	if err != nil {
		return result, fmt.Errorf("应用已安装，但启动失败：%w", err)
	}
	launched, err := guest.DecodeLaunch(data)
	result.PID, result.FrontmostVerified, result.Warning = launched.PID, launched.FrontmostVerified, launched.Warning
	if err != nil {
		return result, fmt.Errorf("应用已安装，但启动未确认：%w", err)
	}
	result.Launched = launched.Started()
	return result, nil
}

type progressReader struct {
	mu          sync.Mutex
	stopped     bool
	reader      io.Reader
	total, read int64
	last        time.Time
	update      Update
}

func (r *progressReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return 0, io.EOF
	}
	n, err := r.reader.Read(p)
	r.read += int64(n)
	if n > 0 && r.total > 0 && (time.Since(r.last) >= 100*time.Millisecond || r.read == r.total) {
		r.last = time.Now()
		r.update("上传 IPA", float32(r.read)/float32(r.total))
	}
	return n, err
}

// net/http can finish draining a request after its response is available. Stop
// joins any in-flight callback and prevents stale upload events after RPC phases.
func (r *progressReader) stop() { r.mu.Lock(); r.stopped = true; r.mu.Unlock() }
