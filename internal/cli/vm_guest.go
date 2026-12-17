package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func runVMGuest(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("需要客体操作 health|version|resolution|launch|screenshot|upload|download|shutdown")
	}
	cmd := args[0]
	flags := flag.NewFlagSet("vm guest "+cmd, flag.ContinueOnError)
	flags.SetOutput(errOut)
	root := flags.String("data-dir", "", "资料库与 daemon 数据目录")
	noStart := flags.Bool("no-start", false, "只连接已有 daemon")
	timeout := flags.Duration("timeout", 2*time.Minute, "等待时间（最长 30 分钟）")
	var dimension int
	if cmd == "screenshot" {
		flags.IntVar(&dimension, "max-dimension", 4096, "最大边长，1–4096")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *timeout <= 0 || *timeout > 30*time.Minute {
		return errors.New("等待时间须为正且不超过 30 分钟")
	}
	r := uiapi.Request{ID: flags.Arg(0), Action: "vm.guest." + cmd}
	n := 1
	switch cmd {
	case "health", "version", "resolution", "shutdown":
	case "launch":
		n, r.Name = 2, flags.Arg(1)
	case "screenshot":
		if dimension < 1 || dimension > 4096 {
			return errors.New("截图最大边长须为 1–4096")
		}
		n, r.Path, r.Name = 2, flags.Arg(1), strconv.Itoa(dimension)
	case "upload":
		n, r.Path, r.Name = 3, flags.Arg(1), flags.Arg(2)
	case "download":
		n, r.Path, r.Name = 3, flags.Arg(2), flags.Arg(1)
	default:
		return fmt.Errorf("未知客体操作 %q", cmd)
	}
	if flags.NArg() != n || r.ID == "" || n >= 2 && r.Name == "" || n >= 2 && cmd != "launch" && r.Path == "" {
		return fmt.Errorf("vm guest %s 需要 %d 个非空参数，首个为 VM_ID", cmd, n)
	}
	if r.Path != "" {
		path, err := filepath.Abs(r.Path)
		if err != nil {
			return err
		}
		r.Path = path
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	client := apiv1.NewClient(*root)
	client.NoStart = *noStart
	defer client.Close()
	event, err := client.Run(ctx, r, nil)
	if err != nil {
		if cmd == "shutdown" && len(event.ResultJSON) > 0 {
			writeStopRecoveryGuidance(errOut, event.ResultJSON)
		}
		return err
	}
	if !json.Valid(event.ResultJSON) {
		return errors.New("daemon 未返回有效的客体操作结果")
	}
	return encode(out, json.RawMessage(event.ResultJSON))
}
