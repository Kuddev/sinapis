package service

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func (s *Service) diagnostics(ctx context.Context, destination string) (uiapi.Event, error) {
	if destination == "" || !filepath.IsAbs(destination) {
		return uiapi.Event{}, errors.New("诊断包需要绝对文件路径")
	}
	if _, err := os.Lstat(destination); err == nil {
		return uiapi.Event{}, errors.New("诊断包路径已经存在，请另选文件名")
	} else if !errors.Is(err, os.ErrNotExist) {
		return uiapi.Event{}, err
	}
	settings, err := s.loadSettings()
	if err != nil {
		return uiapi.Event{}, err
	}
	s.mu.Lock()
	snapshot := cloneSnapshot(s.last)
	s.mu.Unlock()
	report := host.InspectDirectory(settings.DataDir)
	checks := make([]map[string]any, 0, len(report.Checks))
	for _, check := range report.Checks {
		checks = append(checks, map[string]any{"name": check.Name, "available": check.Available, "state": check.State, "blocking": check.Blocking})
	}
	devices := make([]map[string]any, 0, len(snapshot.Devices))
	for _, device := range snapshot.Devices {
		devices = append(devices, map[string]any{"system": known(device.System, "ios", "macos", "android", "windows", "linux"),
			"state":     known(device.State, "running", "stopped", "starting", "stopping", "provisioning", "failed", "attention", "unknown"),
			"resources": device.Resources})
	}
	tasks := make([]map[string]any, 0, len(snapshot.Tasks))
	for _, task := range snapshot.Tasks {
		tasks = append(tasks, map[string]any{"state": known(task.State, "waiting", "running", "paused", "completed", "failed", "cancelled"), "steps": len(task.Steps)})
	}
	redacted := toDisk(settings)
	redacted.DataDir, redacted.WSLHelper, redacted.WSLDistro = configured(settings.DataDir), configured(settings.WSLHelper), configured(settings.WSLDistro)
	redacted.Proxy, redacted.Mirror = redactURL(settings.Proxy), redactURL(settings.Mirror)
	entries := []struct {
		name  string
		value any
	}{
		{"manifest.json", map[string]any{"format": 1, "created": time.Now().UTC(), "os": runtime.GOOS, "arch": runtime.GOARCH}},
		{"configuration.json", redacted},
		{"environment.json", map[string]any{"os": report.OS, "arch": report.Arch, "wsl": report.WSL, "checks": checks}},
		{"state.json", map[string]any{"revision": snapshot.Revision, "devices": devices, "tasks": tasks, "runtime_count": len(snapshot.Runtimes)}},
	}
	f, err := os.CreateTemp(filepath.Dir(destination), ".sinapis-diagnostics-*.tmp")
	if err != nil {
		return uiapi.Event{}, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := f.Chmod(0600); err != nil {
		return uiapi.Event{}, err
	}
	archive := zip.NewWriter(f)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return uiapi.Event{}, err
		}
		w, err := archive.Create(entry.name)
		if err != nil {
			return uiapi.Event{}, err
		}
		if err := json.NewEncoder(w).Encode(entry.value); err != nil {
			return uiapi.Event{}, err
		}
	}
	if err := archive.Close(); err != nil {
		return uiapi.Event{}, err
	}
	if err := f.Sync(); err != nil {
		return uiapi.Event{}, err
	}
	if err := f.Close(); err != nil {
		return uiapi.Event{}, err
	}
	if err := ctx.Err(); err != nil {
		return uiapi.Event{}, err
	}
	if err := exportExclusive(f.Name(), destination); err != nil {
		return uiapi.Event{}, fmt.Errorf("保存诊断包：%w", err)
	}
	return uiapi.Event{Stage: "诊断包已导出", Detail: destination}, nil
}

// Export with exclusive creation also works on portable filesystems without
// hard-link support. An incomplete copy is removed before returning an error.
func exportExclusive(source, destination string) (err error) {
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := dst.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(destination)
		}
	}()
	if _, err = io.Copy(dst, src); err != nil {
		return err
	}
	return dst.Sync()
}

func configured(value string) string {
	if value == "" {
		return ""
	}
	return "<configured>"
}

func redactURL(value string) string {
	if value == "" {
		return ""
	}
	u, err := url.Parse(value)
	if err != nil || u.Host == "" {
		return "<configured>"
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
}

func known(value string, choices ...string) string {
	for _, choice := range choices {
		if choice == value {
			return value
		}
	}
	return "unknown"
}
