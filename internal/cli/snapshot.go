package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func runVMSnapshot(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法：sinapis vm snapshot create|list|restore|delete [--directory BUNDLE | VM_ID] [--name NAME]")
	}
	sub := args[0]
	flags := flag.NewFlagSet("vm snapshot "+sub, flag.ContinueOnError)
	flags.SetOutput(errOut)
	root := flags.String("data-dir", "", "资料库与 daemon 数据目录")
	noStart := flags.Bool("no-start", false, "只连接已有 daemon，不自动启动")
	directory := flags.String("directory", "", "已停止的 iOS VM bundle 目录")
	live := flags.Bool("live", false, "要求使用正在运行或已暂停设备的 QMP 热快照")
	runtimeDir := flags.String("runtime", "", "包含 qemu-img 的引擎运行时目录（可选）")
	name := flags.String("name", "", "快照名称（仅限字母、数字、点、横杠与下划线）")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	switch sub {
	case "create", "list", "restore", "delete":
	default:
		return fmt.Errorf("未知快照操作：%s（支持 create|list|restore|delete）", sub)
	}
	if sub != "list" && *name == "" {
		return fmt.Errorf("vm snapshot %s 需要通过 --name 指定快照名称", sub)
	}

	targetDir := *directory
	resolvedRuntime := *runtimeDir
	if targetDir == "" {
		if flags.NArg() != 1 {
			return fmt.Errorf("vm snapshot %s 需要指定 --directory BUNDLE 或一个 VM_ID", sub)
		}
		id := flags.Arg(0)
		client := apiv1.NewClient(*root)
		client.NoStart = *noStart
		defer client.Close()
		// A local qemu-img override applies only when creating a cold bundle baseline.
		if resolvedRuntime == "" || sub != "create" || *live {
			result, err := client.Run(ctx, uiapi.Request{Action: "snapshot." + sub, ID: id, Name: *name, SnapshotLive: *live}, nil)
			if err != nil {
				return err
			}
			if !json.Valid(result.ResultJSON) {
				return errors.New("daemon 快照操作缺少有效的结果")
			}
			return encode(out, json.RawMessage(result.ResultJSON))
		}
		result, err := client.Run(ctx, uiapi.Request{Action: "refresh"}, nil)
		if err != nil {
			return err
		}
		var matched *uiapi.Device
		if result.Snapshot != nil {
			for i := range result.Snapshot.Devices {
				if result.Snapshot.Devices[i].ID == id {
					matched = &result.Snapshot.Devices[i]
					break
				}
			}
		}
		if matched == nil {
			return errors.New("未找到匹配的设备 ID")
		}
		if matched.State != "stopped" && matched.State != "failed" {
			return errors.New("--runtime 用于停机态创建冷快照，运行中请省略该选项")
		}
		targetDir = matched.Directory

	} else if *live {
		return errors.New("--live 需要指定由 daemon 管理的 VM_ID")
	} else if flags.NArg() != 0 {
		return errors.New("指定 --directory 时不接受额外位置参数")
	}

	absDir, err := filepath.Abs(targetDir)
	if err != nil {
		return err
	}

	result, err := vm.ColdSnapshot(ctx, absDir, "snapshot."+sub, *name, vm.SnapshotOptions{RuntimeDir: resolvedRuntime})
	if err != nil {
		return err
	}
	return encode(out, result)
}
