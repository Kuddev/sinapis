package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/store"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func (s *Service) openPath(ctx context.Context, path string) (uiapi.Event, error) {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return uiapi.Event{}, errors.New("打开位置需要有效的本机绝对路径")
	}
	if _, err := os.Stat(path); err != nil {
		return uiapi.Event{}, err
	}
	if err := ctx.Err(); err != nil {
		return uiapi.Event{}, err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer.exe", path)
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	if err := cmd.Start(); err != nil {
		return uiapi.Event{}, err
	}
	go cmd.Wait()
	return uiapi.Event{Stage: "已打开位置"}, nil
}

func (s *Service) testProxy(ctx context.Context, settings *uiapi.Settings) (uiapi.Event, error) {
	if settings == nil {
		return uiapi.Event{}, errors.New("缺少网络设置")
	}
	if err := validateSettings(*settings); err != nil {
		return uiapi.Event{}, err
	}
	effective := *settings
	if saved, err := s.loadSettings(); err == nil {
		if publicURL(saved.Proxy) == effective.Proxy {
			effective.Proxy = saved.Proxy
		}
	}
	settings = &effective
	transport := http.DefaultTransport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	proxy, err := store.ProxyFor(store.Options{ProxyMode: settings.ProxyMode, Proxy: settings.Proxy, ProxyHost: settings.ProxyHost, ProxyPort: settings.ProxyPort})
	if err != nil {
		return uiapi.Event{}, err
	}
	transport.Proxy = proxy
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.apple.com/library/test/success.html", nil)
	if err != nil {
		return uiapi.Event{}, err
	}
	start := time.Now()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return uiapi.Event{Stage: "无法连接"}, errors.New("代理测试无法连接 Apple，请检查地址、端口和网络")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return uiapi.Event{Stage: "无法连接"}, fmt.Errorf("网络测试返回 HTTP %d", resp.StatusCode)
	}
	return uiapi.Event{Stage: "连接正常", Detail: fmt.Sprintf("连接正常 · %d ms", time.Since(start).Milliseconds())}, nil
}
