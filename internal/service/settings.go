package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

const maxSettingsBytes = 1 << 20

type settingsFile struct {
	Version  int           `json:"version"`
	Settings *diskSettings `json:"settings"`
}

type diskSettings struct {
	ProxySecret         string `json:"proxy_secret,omitempty"`
	MirrorSecret        string `json:"mirror_secret,omitempty"`
	Appearance          string `json:"appearance"`
	Language            string `json:"language"`
	ReduceMotion        bool   `json:"reduce_motion"`
	DataDir             string `json:"data_dir"`
	Proxy               string `json:"proxy"`
	Mirror              string `json:"mirror"`
	WSLDistro           string `json:"wsl_distro"`
	WSLHelper           string `json:"wsl_helper"`
	Onboarded           bool   `json:"onboarded"`
	StartAtLogin        bool   `json:"start_at_login"`
	CheckUpdates        bool   `json:"check_updates"`
	AutoUpdateEngines   bool   `json:"auto_update_engines"`
	CrashReports        bool   `json:"crash_reports"`
	CloseBehavior       string `json:"close_behavior"`
	ProxyMode           string `json:"proxy_mode"`
	ProxyHost           string `json:"proxy_host"`
	ProxyPort           string `json:"proxy_port"`
	DownloadSource      string `json:"download_source"`
	DownloadConcurrency int    `json:"download_concurrency"`
	LimitMBps           int    `json:"limit_mbps"`
	TranslationThreads  int    `json:"translation_threads"`
	Trim                bool   `json:"trim"`
	WindowBounds        [4]int `json:"window_bounds"`
}

func toDisk(s uiapi.Settings) diskSettings {
	return diskSettings{Appearance: s.Appearance, Language: s.Language, ReduceMotion: s.ReduceMotion, DataDir: s.DataDir, Proxy: s.Proxy, Mirror: s.Mirror, WSLDistro: s.WSLDistro, WSLHelper: s.WSLHelper, Onboarded: s.Onboarded, StartAtLogin: s.StartAtLogin, CheckUpdates: s.CheckUpdates, AutoUpdateEngines: s.AutoUpdateEngines, CrashReports: s.CrashReports, CloseBehavior: s.CloseBehavior, ProxyMode: s.ProxyMode, ProxyHost: s.ProxyHost, ProxyPort: s.ProxyPort, DownloadSource: s.DownloadSource, DownloadConcurrency: s.DownloadConcurrency, LimitMBps: s.LimitMBps, TranslationThreads: s.TranslationThreads, Trim: s.Trim, WindowBounds: s.WindowBounds}
}
func (d diskSettings) ui() uiapi.Settings {
	return uiapi.Settings{Appearance: d.Appearance, Language: d.Language, ReduceMotion: d.ReduceMotion, DataDir: d.DataDir, Proxy: d.Proxy, Mirror: d.Mirror, WSLDistro: d.WSLDistro, WSLHelper: d.WSLHelper, Onboarded: d.Onboarded, StartAtLogin: d.StartAtLogin, CheckUpdates: d.CheckUpdates, AutoUpdateEngines: d.AutoUpdateEngines, CrashReports: d.CrashReports, CloseBehavior: d.CloseBehavior, ProxyMode: d.ProxyMode, ProxyHost: d.ProxyHost, ProxyPort: d.ProxyPort, DownloadSource: d.DownloadSource, DownloadConcurrency: d.DownloadConcurrency, LimitMBps: d.LimitMBps, TranslationThreads: d.TranslationThreads, Trim: d.Trim, WindowBounds: d.WindowBounds}
}

func (s *Service) loadSettings() (uiapi.Settings, error) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	root, err := s.root()
	if err != nil {
		return uiapi.Settings{}, err
	}
	defaults := uiapi.Settings{Appearance: "system", Language: "zh-CN", DataDir: filepath.Join(root, "data"), CheckUpdates: true, CloseBehavior: "exit", ProxyMode: "system", DownloadConcurrency: 4, DownloadSource: "apple"}
	if s.DefaultDataDir != "" {
		defaults.DataDir = s.DefaultDataDir
	}
	filename := filepath.Join(root, "settings.json")
	stat, err := os.Lstat(filename)
	if errors.Is(err, os.ErrNotExist) {
		return defaults, nil
	}
	if err != nil {
		return uiapi.Settings{}, fmt.Errorf("读取设置：%w", err)
	}
	if !stat.Mode().IsRegular() || stat.Size() > maxSettingsBytes {
		return uiapi.Settings{}, errors.New("设置必须是小于 1 MiB 的普通 JSON 文件")
	}
	f, err := os.Open(filename)
	if err != nil {
		return uiapi.Settings{}, fmt.Errorf("读取设置：%w", err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return uiapi.Settings{}, err
	}
	if !os.SameFile(stat, opened) || !opened.Mode().IsRegular() || opened.Size() > maxSettingsBytes {
		return uiapi.Settings{}, errors.New("设置文件在读取前已变化，请重试")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSettingsBytes+1))
	if err != nil {
		return uiapi.Settings{}, err
	}
	if len(data) > maxSettingsBytes {
		return uiapi.Settings{}, errors.New("设置超过 1 MiB 上限")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var stored settingsFile
	if err := decoder.Decode(&stored); err != nil {
		return uiapi.Settings{}, fmt.Errorf("设置 JSON 无效：%w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return uiapi.Settings{}, errors.New("设置文件含有多余的 JSON 内容")
	}
	if stored.Version != 1 || stored.Settings == nil {
		return uiapi.Settings{}, errors.New("设置版本未知或缺少 settings")
	}
	if publicURL(stored.Settings.Proxy) != stored.Settings.Proxy || publicURL(stored.Settings.Mirror) != stored.Settings.Mirror {
		if err := s.prepareSecrets(stored.Settings, diskSettings{}); err != nil {
			return uiapi.Settings{}, err
		}
		if err := s.writeSettings(context.Background(), root, *stored.Settings); err != nil {
			return uiapi.Settings{}, err
		}
	}
	settings := stored.Settings.ui()
	if err := s.reveal(&settings.Proxy, stored.Settings.ProxySecret); err != nil {
		return uiapi.Settings{}, err
	}
	if err := s.reveal(&settings.Mirror, stored.Settings.MirrorSecret); err != nil {
		return uiapi.Settings{}, err
	}
	if err := validateSettings(settings); err != nil {
		return uiapi.Settings{}, fmt.Errorf("设置内容无效：%w", err)
	}
	return settings, nil
}

func (s *Service) saveSettings(ctx context.Context, settings uiapi.Settings) error {
	if err := validateSettings(settings); err != nil {
		return err
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := s.root()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(settings.DataDir, 0700); err != nil {
		return fmt.Errorf("创建数据目录：%w", err)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return fmt.Errorf("创建设置目录：%w", err)
	}
	previous, err := previousSettings(root)
	if err != nil {
		return err
	}
	stored := toDisk(settings)
	if err = s.prepareSecrets(&stored, previous); err != nil {
		return err
	}
	if err = s.writeSettings(ctx, root, stored); err != nil {
		for _, pair := range [][2]string{{stored.ProxySecret, previous.ProxySecret}, {stored.MirrorSecret, previous.MirrorSecret}} {
			if pair[0] != "" && pair[0] != pair[1] {
				s.secretStore().Delete(pair[0])
			}
		}
		return err
	}
	for _, pair := range [][2]string{{previous.ProxySecret, stored.ProxySecret}, {previous.MirrorSecret, stored.MirrorSecret}} {
		if pair[0] != "" && pair[0] != pair[1] {
			s.secretStore().Delete(pair[0])
		}
	}
	return nil
}

func validateSettings(s uiapi.Settings) error {
	switch s.Appearance {
	case "system", "light", "dark", "classic-light", "classic-dark":
	default:
		return errors.New("外观设置无效")
	}
	if s.DownloadConcurrency < 0 || s.DownloadConcurrency > 16 || s.LimitMBps < 0 || s.LimitMBps > 100000 {
		return errors.New("下载并发数或限速无效")
	}
	if s.TranslationThreads != 0 && s.TranslationThreads != 4 && s.TranslationThreads != 8 && s.TranslationThreads != 16 {
		return errors.New("转译线程数无效")
	}
	if s.CloseBehavior != "" && s.CloseBehavior != "exit" && s.CloseBehavior != "tray" {
		return errors.New("关闭窗口行为无效")
	}
	if s.ProxyMode != "" && s.ProxyMode != "none" && s.ProxyMode != "system" && s.ProxyMode != "manual" {
		return errors.New("代理模式无效")
	}
	if s.Language != "zh-CN" && s.Language != "en" {
		return errors.New("语言必须是 zh-CN 或 en")
	}
	if s.DataDir == "" || !filepath.IsAbs(s.DataDir) || strings.IndexByte(s.DataDir, 0) >= 0 {
		return errors.New("数据目录必须是绝对路径")
	}
	for name, value := range map[string]string{"代理": s.Proxy, "镜像源": s.Mirror} {
		if value == "" {
			continue
		}
		u, err := url.Parse(value)
		if err != nil || u.Host == "" || u.Fragment != "" {
			return fmt.Errorf("%s地址无效", name)
		}
		if u.Scheme != "http" && u.Scheme != "https" && !(name == "代理" && (u.Scheme == "socks5" || u.Scheme == "socks5h")) {
			return fmt.Errorf("%s协议不受支持", name)
		}
	}
	if strings.ContainsAny(s.WSLDistro, "\x00\r\n") || strings.ContainsAny(s.WSLHelper, "\x00\r\n") {
		return errors.New("WSL 配置不能包含控制字符")
	}
	return nil
}

func atomicWrite(ctx context.Context, destination string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(destination), ".sinapis-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	defer f.Close()
	if err := f.Chmod(0600); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return replaceFile(name, destination)
}
