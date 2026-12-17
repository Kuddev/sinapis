// Package control adapts the desktop to native IPC or the WSL-hosted CLI.
package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/vm"
)

type Options struct {
	DataDir, WSLDistro, WSLHelper string
	TranslationThreads            int
}

// useWSL is an explicit compatibility route; native IPC is the Windows default.
func (o Options) useWSL() bool { return runtime.GOOS == "windows" && o.WSLDistro != "" }

func (o Options) native(ctx context.Context, operation string, spec vm.Spec, id string) (any, error) {
	c, err := daemon.NewClient(o.DataDir)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if err := c.Ensure(ctx); err != nil {
		return nil, err
	}
	switch operation {
	case "list":
		return c.List(ctx)
	case "create":
		return c.Create(ctx, spec)
	case "start":
		return c.Start(ctx, id)
	case "stop":
		return c.Stop(ctx, id)
	case "pause", "resume":
		return c.SetPaused(ctx, id, operation == "pause")
	case "log":
		return c.Log(ctx, id)
	}
	return nil, errors.New("未知 VM 操作")
}

func (o Options) wsl(ctx context.Context, operation string, spec vm.Spec, id string) ([]byte, error) {
	base := []string{}
	if o.WSLDistro != "" {
		base = append(base, "--distribution", o.WSLDistro)
	}
	helper := o.WSLHelper
	if helper == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		candidate := filepath.Join(filepath.Dir(exe), "wsl", "sinapis")
		if _, err := os.Stat(candidate); err != nil {
			return nil, errors.New("找不到随包附带的 wsl/sinapis；请在运行时页面指定 WSL 内的 CLI 路径")
		}
		args := append(append([]string{}, base...), "--exec", "wslpath", "-a", "-u", candidate)
		cmd := exec.CommandContext(ctx, "wsl.exe", args...)
		hideWindow(cmd)
		data, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("转换 WSL helper 路径：%w", err)
		}
		helper = strings.TrimSpace(string(data))
	}
	if !strings.HasPrefix(helper, "/") {
		return nil, errors.New("WSL CLI 路径必须是 Linux 绝对路径")
	}
	args := append(append([]string{}, base...), "--exec", helper, "vm", operation)
	if o.DataDir != "" {
		args = append(args, "--data-dir", o.DataDir)
	}
	if operation == "create" {
		args = append(args, "--directory", spec.Directory, "--runtime", spec.Runtime, "--name", spec.Name, "--engine", "vphone-linux", "--cid", fmt.Sprint(spec.CID), "--endpoint", spec.Endpoint)
	}
	if id != "" {
		args = append(args, id)
	}
	cmd := exec.CommandContext(ctx, "wsl.exe", args...)
	hideWindow(cmd)
	data, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("WSL CLI：%s", strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, err
	}
	return data, nil
}

func (o Options) List(ctx context.Context) ([]vm.Record, error) {
	if !o.useWSL() {
		value, err := o.native(ctx, "list", vm.Spec{}, "")
		if err != nil {
			return nil, err
		}
		return value.([]vm.Record), nil
	}
	data, err := o.wsl(ctx, "list", vm.Spec{}, "")
	if err != nil {
		return nil, err
	}
	var result []vm.Record
	err = json.Unmarshal(data, &result)
	return result, err
}
func (o Options) Create(ctx context.Context, spec vm.Spec) (vm.Spec, error) {
	if !o.useWSL() {
		value, err := o.native(ctx, "create", spec, "")
		if err != nil {
			return vm.Spec{}, err
		}
		return value.(vm.Spec), nil
	}
	data, err := o.wsl(ctx, "create", spec, "")
	if err != nil {
		return vm.Spec{}, err
	}
	var result vm.Spec
	err = json.Unmarshal(data, &result)
	return result, err
}
func (o Options) Action(ctx context.Context, operation, id string) (vm.Record, error) {
	if operation != "start" && operation != "stop" && operation != "pause" && operation != "resume" {
		return vm.Record{}, errors.New("未知设备操作")
	}
	if !o.useWSL() {
		value, err := o.native(ctx, operation, vm.Spec{}, id)
		if err != nil {
			return vm.Record{}, err
		}
		return value.(vm.Record), nil
	}
	data, err := o.wsl(ctx, operation, vm.Spec{}, id)
	if err != nil {
		return vm.Record{}, err
	}
	var result vm.Record
	err = json.Unmarshal(data, &result)
	return result, err
}
func (o Options) Log(ctx context.Context, id string) (string, error) {
	if !o.useWSL() {
		value, err := o.native(ctx, "log", vm.Spec{}, id)
		if err != nil {
			return "", err
		}
		return value.(string), nil
	}
	data, err := o.wsl(ctx, "log", vm.Spec{}, id)
	return string(data), err
}

// ResumeUnlock explicitly resumes a paused iOS VM and performs one unlock
// attempt, returning the 4-phase status without altering ordinary Action("resume")
// behavior (E04).
func (o Options) ResumeUnlock(ctx context.Context, id string) (vm.Record, daemon.ResumeUnlockStatus, error) {
	if o.useWSL() {
		return vm.Record{}, daemon.ResumeUnlockStatus{}, errors.New("WSL 兼容路由暂不支持继续并解锁，请使用原生 daemon")
	}
	c, err := daemon.NewClient(o.DataDir)
	if err != nil {
		return vm.Record{}, daemon.ResumeUnlockStatus{}, err
	}
	defer c.Close()
	if err := c.Ensure(ctx); err != nil {
		return vm.Record{}, daemon.ResumeUnlockStatus{}, err
	}
	return c.ResumeUnlock(ctx, id)
}
