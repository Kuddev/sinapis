package cli

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func runTask(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 || (args[0] != "resume" && args[0] != "retry" && args[0] != "pause" && args[0] != "cancel" && args[0] != "attach-install") {
		return errors.New("用法：sinapis task resume|retry|pause|cancel|attach-install [--data-dir DIR] [--inputs INSTALL.json] TASK_ID")
	}
	f := flag.NewFlagSet("task "+args[0], flag.ContinueOnError)
	f.SetOutput(errOut)
	root := f.String("data-dir", "", "daemon 数据目录")
	noStart := f.Bool("no-start", false, "只连接已有 daemon")
	var wait time.Duration
	if args[0] == "resume" || args[0] == "retry" {
		f.DurationVar(&wait, "wait", 0, "等待准备任务结束并输出分步计时，例如 4h")
	}
	var inputs string
	if args[0] == "attach-install" {
		f.StringVar(&inputs, "inputs", "", "SSH 恢复树、凭据路径和 CFW 清单的安装输入 JSON")
	}
	if err := f.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	id := f.Arg(0)
	if raw, err := hex.DecodeString(id); f.NArg() != 1 || err != nil || len(raw) != 16 || strings.ToLower(id) != id {
		return errors.New("任务操作需要一个有效的任务 ID")
	}
	if args[0] == "attach-install" {
		if inputs == "" {
			return errors.New("attach-install 需要 --inputs INSTALL.json")
		}
		var err error
		inputs, err = filepath.Abs(inputs)
		if err != nil {
			return err
		}
	}
	client := apiv1.NewClient(*root)
	client.NoStart = *noStart
	defer client.Close()
	request := uiapi.Request{Action: "task." + args[0], ID: id, Path: inputs}
	if wait != 0 {
		return waitPreparation(ctx, client, request, wait, out, errOut)
	}
	return apiClientRun(ctx, client, request, out, errOut)
}
