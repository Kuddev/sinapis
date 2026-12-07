package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
)

func runDebug(ctx context.Context, command string, args []string, out, errOut io.Writer) error {
	flags := flag.NewFlagSet("ios "+command, flag.ContinueOnError)
	flags.SetOutput(errOut)
	endpoint := flags.String("endpoint", guest.DefaultEndpoint(), "vphoned vsock 或回环 HTTP 地址")
	defaultTimeout := 90 * time.Second
	if command == "unlock" {
		defaultTimeout = 5 * time.Minute
	}
	timeout := flags.Duration("timeout", defaultTimeout, "操作总超时")
	var logs guest.LogOptions
	var filter, cursor, bundleID, output string
	var limit, maxDimension int
	switch command {
	case "logs":
		flags.Float64Var(&logs.Seconds, "seconds", 10, "采集时间，0.1–60 秒")
		flags.IntVar(&logs.MaxLines, "max-lines", 500, "最多返回 1–5000 条日志")
		flags.StringVar(&logs.Process, "process", "", "应用可执行文件名")
		flags.StringVar(&logs.Level, "level", "all", "all/debug/info/default/notice/error/fault")
		flags.StringVar(&logs.Subsystem, "subsystem", "", "日志子系统")
		flags.StringVar(&logs.Category, "category", "", "日志分类")
		flags.StringVar(&logs.MessageContains, "contains", "", "日志文本筛选")
	case "apps", "crashes":
		flags.IntVar(&limit, "limit", 100, "每页最多 1–1000 项")
		flags.StringVar(&cursor, "cursor", "", "上页返回的 next_cursor")
		if command == "apps" {
			flags.StringVar(&filter, "filter", "all", "all/running/user/system")
		} else {
			flags.StringVar(&bundleID, "bundle-id", "", "筛选应用 bundle ID")
		}
	case "screenshot":
		flags.StringVar(&output, "output", "", "保存为新的 JPEG 文件")
		flags.IntVar(&maxDimension, "max-dimension", 1920, "最长边，1–4096 像素")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *timeout <= 0 {
		return errors.New("timeout 必须大于 0")
	}
	positions := 0
	if command == "terminate" || command == "crash" {
		positions = 1
	}
	if flags.NArg() != positions {
		return fmt.Errorf("%s 需要 %d 个位置参数；标志必须放在参数之前", command, positions)
	}
	if command == "logs" {
		if err := logs.Validate(); err != nil {
			return err
		}
		if time.Duration(logs.Seconds*float64(time.Second)) >= *timeout {
			return errors.New("timeout 必须大于日志采集时间")
		}
	}
	if command == "screenshot" && output == "" {
		return errors.New("screenshot 需要 --output FILE.jpg")
	}
	client, err := guest.New(*endpoint)
	if err != nil {
		return err
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	var result any
	switch command {
	case "apps":
		result, err = client.Apps(ctx, filter, cursor, limit)
	case "foreground":
		result, err = client.Foreground(ctx)
	case "unlock":
		err = client.UnlockScreen(ctx)
		result = map[string]any{"locked": false}
	case "terminate":
		result, err = client.Terminate(ctx, flags.Arg(0))
	case "logs":
		result, err = client.Logs(ctx, logs)
	case "crashes":
		result, err = client.CrashReports(ctx, bundleID, cursor, limit)
	case "crash":
		result, err = client.CrashReport(ctx, flags.Arg(0))
	case "screenshot":
		var shot guest.Screenshot
		shot, err = client.Screenshot(ctx, maxDimension)
		if err == nil {
			err = saveDebugScreenshot(output, shot.Data)
			result = map[string]any{"path": output, "mime_type": shot.MIMEType, "width": shot.Width, "height": shot.Height, "bytes": shot.Bytes, "source": "vphoned screen.screenshot"}
		}
	default:
		return fmt.Errorf("未知调试命令 %q", command)
	}
	if err != nil {
		return err
	}
	return encode(out, result)
}

func saveDebugScreenshot(name string, data []byte) (err error) {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("创建截图文件：%w", err)
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(name)
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	return f.Close()
}
