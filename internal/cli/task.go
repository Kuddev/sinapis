package cli

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"io"
	"strings"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func runTask(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 || (args[0] != "resume" && args[0] != "retry" && args[0] != "cancel") {
		return errors.New("用法：sinapis task resume|retry|cancel [--data-dir DIR] TASK_ID")
	}
	f := flag.NewFlagSet("task "+args[0], flag.ContinueOnError)
	f.SetOutput(errOut)
	root := f.String("data-dir", "", "daemon 数据目录")
	noStart := f.Bool("no-start", false, "只连接已有 daemon")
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
	client := apiv1.NewClient(*root)
	client.NoStart = *noStart
	defer client.Close()
	return apiClientRun(ctx, client, uiapi.Request{Action: "task." + args[0], ID: id}, out, errOut)
}
