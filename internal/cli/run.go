package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/workflow"
)

const Help = `Sinapis / 芥子 v0.1 开发预览

用法：
  sinapis doctor
  sinapis daemon [--data-dir DIR]
  sinapis vm create --directory BUNDLE --runtime RUNTIME --name NAME [--cid 3]
  sinapis vm list|start|stop|log [--data-dir DIR] [VM_ID]
  sinapis recipe list
  sinapis runtime fetch [--cache DIR] [--proxy URL] RECIPE
  sinapis cache list|remove [--cache DIR] [SHA256]
  sinapis ipa inspect FILE.ipa
  sinapis ios health [--endpoint vsock://3:1339] [--timeout 15s]
  sinapis ios install [--endpoint ...] [--launch] [--timeout 10m] FILE.ipa
  sinapis ios launch [--endpoint ...] [--timeout 30s] BUNDLE_ID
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
	if args[0] == "vm" {
		return runVM(ctx, args[1:], out, errOut)
	}
	if args[0] == "cache" {
		return runCache(args[1:], out, errOut)
	}
	if len(args) == 1 && args[0] == "doctor" {
		return encode(out, host.Inspect())
	}
	if len(args) == 3 && args[0] == "ipa" && args[1] == "inspect" {
		info, err := ipa.Inspect(args[2])
		if err != nil {
			return err
		}
		return encode(out, info)
	}
	if len(args) < 2 || args[0] != "ios" {
		return errors.New("未知命令；运行 sinapis help 查看用法")
	}
	command := args[1]
	if command == "bridge" {
		return runBridge(ctx, args[2:], out, errOut)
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
	client, err := guest.New(*endpoint)
	if err != nil {
		return err
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	switch command {
	case "health":
		reply, err := client.Health(ctx)
		if err != nil {
			return err
		}
		return encode(out, reply)
	case "launch":
		reply, err := client.RPC(ctx, "apps.launch", map[string]string{"bundle_id": flags.Arg(0)})
		if err != nil {
			return err
		}
		return encode(out, reply)
	default:
		result, err := workflow.Install(ctx, client, flags.Arg(0), launch, func(stage string, progress float32) {
			if progress < 0 {
				fmt.Fprintln(errOut, stage)
			}
		})
		if writeErr := encode(out, result); writeErr != nil {
			return writeErr
		}
		return err
	}
}
