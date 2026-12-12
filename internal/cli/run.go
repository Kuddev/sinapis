package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

const Help = `Sinapis / 芥子 v0.1 开发预览

用法：
  sinapis doctor
  sinapis daemon [--data-dir DIR]
  sinapis mcp [--data-dir DIR] [--no-start]
  sinapis vm create --directory BUNDLE --runtime RUNTIME --name NAME [--cid 3]
  sinapis vm provision --inputs INPUTS.json --directory NEW_BUNDLE --version VERSION
  sinapis vm list|start|stop|log [--data-dir DIR] [VM_ID]
  sinapis vm display-scale --scale 1|2|3 [--stop] [--directory BUNDLE | VM_ID]
  sinapis vm snapshot create|list|restore|delete [--name NAME] [--directory BUNDLE | [--live] VM_ID]
  sinapis task resume|retry|pause|cancel [--data-dir DIR] TASK_ID
  sinapis task attach-install [--data-dir DIR] --inputs INSTALL.json TASK_ID
  sinapis recipe list
  sinapis runtime fetch [--cache DIR] [--proxy URL] RECIPE
  sinapis cache list|remove [--cache DIR] [SHA256]
  sinapis ipa inspect FILE.ipa
  sinapis ios prepare-guest --payload BULK.json --originals DIR --firmware-helper EXE --donor IM4P --output PAYLOAD.json
  sinapis ios health [--endpoint vsock://3:1339] [--timeout 15s]
  sinapis ios install [--endpoint ...] [--launch] [--timeout 10m] FILE.ipa
  sinapis ios launch [--endpoint ...] [--timeout 30s] BUNDLE_ID
  sinapis ios apps [--endpoint ...] [--filter running] [--limit 100] [--cursor ...]
  sinapis ios foreground [--endpoint ...]
  sinapis ios unlock [--endpoint ...] [--timeout 5m]
  sinapis ios terminate [--endpoint ...] BUNDLE_ID
  sinapis ios logs [--endpoint ...] [--process NAME] [--seconds 10] [--max-lines 500]
  sinapis ios crashes [--endpoint ...] [--bundle-id ID] [--limit 100] [--cursor ...]
  sinapis ios crash [--endpoint ...] GUEST_REPORT_PATH
  sinapis ios screenshot [--endpoint ...] --output FILE.jpg [--max-dimension 1920]
  sinapis ios ui snapshot|query|click|fill|wait|assert [--endpoint ...] [--selector SEL]
  sinapis ios bridge [--endpoint vsock://3:1339] [--listen 127.0.0.1:1339]

先启动已有的完整 iOS VM。标志放在 FILE / BUNDLE_ID 之前。
Linux 默认使用 vsock；其他平台需要显式配置本地代理转发。
`

func encode(out io.Writer, value any) error {
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	return e.Encode(value)
}

func Run(ctx context.Context, args []string, out, errOut io.Writer) error {
	filtered := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "--json" {
			ctx = context.WithValue(ctx, jsonKey{}, true)
		} else {
			filtered = append(filtered, arg)
		}
	}
	args = filtered
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		_, err := io.WriteString(out, Help)
		return err
	}
	if args[0] == "runtime" || args[0] == "recipe" {
		return runRuntime(ctx, args, out, errOut)
	}
	if args[0] == "daemon" {
		return runDaemon(ctx, args[1:], errOut)
	}
	if args[0] == "mcp" {
		return runMCP(ctx, args[1:], out, errOut)
	}
	if args[0] == "vm" {
		return runVM(ctx, args[1:], out, errOut)
	}
	if args[0] == "task" {
		return runTask(ctx, args[1:], out, errOut)
	}
	if args[0] == "cache" {
		return runCache(ctx, args[1:], out, errOut)
	}
	if len(args) == 1 && args[0] == "doctor" {
		return apiRun(ctx, "", uiapi.Request{Action: "doctor"}, out, errOut)
	}
	if len(args) == 3 && args[0] == "ipa" && args[1] == "inspect" {
		path, err := filepath.Abs(args[2])
		if err != nil {
			return fmt.Errorf("解析 IPA 路径: %w", err)
		}
		return apiRun(ctx, "", uiapi.Request{Action: "ipa.inspect", Path: path}, out, errOut)
	}
	if len(args) < 2 || args[0] != "ios" {
		return errors.New("未知命令；运行 sinapis help 查看用法")
	}
	command := args[1]
	if command == "bridge" {
		return runBridge(ctx, args[2:], out, errOut)
	}
	if command == "ui" {
		return runIOSUI(ctx, args[2:], out, errOut)
	}
	if command == "prepare-guest" {
		return runPrepareGuest(ctx, args[2:], out, errOut)
	}
	switch command {
	case "apps", "foreground", "terminate", "logs", "crashes", "crash", "screenshot", "unlock":
		return runDebug(ctx, command, args[2:], out, errOut)
	}
	if command != "health" && command != "install" && command != "launch" {
		return fmt.Errorf("未知 iOS 命令 %q", command)
	}
	flags := flag.NewFlagSet("ios "+command, flag.ContinueOnError)
	flags.SetOutput(errOut)
	endpoint := flags.String("endpoint", guest.DefaultEndpoint(), "vphoned vsock 或回环 HTTP 地址")
	defaultTimeout := 15 * time.Second
	if command == "install" {
		defaultTimeout = 10 * time.Minute
	}
	if command == "launch" {
		defaultTimeout = 30 * time.Second
	}
	timeout := flags.Duration("timeout", defaultTimeout, "操作总超时")
	var launch bool
	if command == "install" {
		flags.BoolVar(&launch, "launch", false, "安装成功后启动应用")
	}
	if err := flags.Parse(args[2:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *timeout <= 0 {
		return errors.New("timeout 必须大于 0")
	}
	if command == "health" && flags.NArg() != 0 {
		return errors.New("health 不接受位置参数")
	}
	if command != "health" && flags.NArg() != 1 {
		return fmt.Errorf("%s 需要一个 FILE.ipa 或 BUNDLE_ID 参数", command)
	}
	if command == "launch" && !ipa.ValidBundleID(flags.Arg(0)) {
		return errors.New("无效的 bundle ID")
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	action := map[string]string{"health": "guest.health", "install": "ipa.install", "launch": "app.launch"}[command]
	request := uiapi.Request{Action: action, Endpoint: *endpoint, ID: flags.Arg(0), Launch: launch}
	if command == "install" {
		path, err := filepath.Abs(flags.Arg(0))
		if err != nil {
			return fmt.Errorf("解析 IPA 路径: %w", err)
		}
		request.Path = path
	}
	return apiRun(ctx, "", request, out, errOut)
}
