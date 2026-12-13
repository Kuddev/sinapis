package app

import (
	"log/slog"
	"slices"
	"strings"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

type settingsField struct{ dirty, focused bool }

// The persisted keys are language independent; translated labels never become
// settings values. Normalize at snapshot ingestion, before dirty comparisons.
func normalizeUISettings(s uiapi.Settings) uiapi.Settings {
	choose := func(field string, value *string, choices []string, fallback string) {
		if !slices.Contains(choices, *value) {
			slog.Warn("using default for invalid UI preference", "field", field)
			*value = fallback
		}
	}
	choose("appearance", &s.Appearance, []string{"system", "light", "dark", "classic-light", "classic-dark"}, "system")
	choose("language", &s.Language, []string{"zh-CN", "en"}, "zh-CN")
	choose("close_behavior", &s.CloseBehavior, []string{"exit", "tray"}, "exit")
	choose("proxy_mode", &s.ProxyMode, []string{"none", "system", "manual"}, "system")
	choose("download_source", &s.DownloadSource, []string{"apple", "auto"}, "auto")
	if s.DownloadConcurrency < 1 || s.DownloadConcurrency > 16 {
		slog.Warn("using default for invalid UI preference", "field", "download_concurrency")
		s.DownloadConcurrency = 4
	}
	if s.LimitMBps < 0 || s.LimitMBps > 100000 {
		slog.Warn("using default for invalid UI preference", "field", "limit_mbps")
		s.LimitMBps = 0
	}
	if !slices.Contains(uiapi.TranslationThreadPresets(), s.TranslationThreads) {
		slog.Warn("using default for invalid UI preference", "field", "translation_threads")
		s.TranslationThreads = 0
	}
	return s
}

func (m *Model) proxyModeLabel(value string) string {
	switch value {
	case "none":
		return m.tr("不使用")
	case "manual":
		return m.tr("手动")
	default:
		return m.tr("跟随系统")
	}
}
func (m *Model) closeBehaviorLabel(value string) string {
	if value == "tray" {
		return m.tr("保持设备在后台运行")
	}
	return m.tr("关闭所有设备并退出")
}
func (m *Model) sourceLabel(value string) string {
	if value == "apple" {
		return m.tr("仅官方源")
	}
	return m.tr("自动选择最快")
}
func dataSubdirectory(root, name string) string {
	separator := "/"
	if strings.Contains(root, "\\") {
		separator = "\\"
	}
	if root == "" {
		return ""
	}
	return strings.TrimRight(root, "/\\") + separator + name
}
