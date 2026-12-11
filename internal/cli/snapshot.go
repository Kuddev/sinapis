package cli

import (
	"context"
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
		if sub != "list" && matched.State != "stopped" && matched.State != "failed" {
			return fmt.Errorf("设备当前状态为 %s，为避免损坏磁盘，请先停止虚拟机再执行快照 %s", matched.State, sub)
		}
		targetDir = matched.Directory
		if resolvedRuntime == "" {
			resolvedRuntime = matched.RuntimePath
		}
	} else if flags.NArg() != 0 {
		return errors.New("指定 --directory 时不接受额外位置参数")
	}

	absDir, err := filepath.Abs(targetDir)
	if err != nil {
		return err
	}

	switch sub {
	case "create":
		rec, err := vm.CreateSnapshot(ctx, absDir, *name, vm.SnapshotOptions{RuntimeDir: resolvedRuntime})
		if err != nil {
			return err
		}
		return encode(out, rec)
	case "list":
		list, err := vm.ListSnapshots(absDir)
		if err != nil {
			return err
		}
		return encode(out, list)
	case "restore":
		rec, err := vm.RestoreSnapshot(ctx, absDir, *name)
		if err != nil {
			return err
		}
		return encode(out, rec)
	case "delete":
		if err := vm.DeleteSnapshot(absDir, *name); err != nil {
			return err
		}
		return encode(out, map[string]any{"deleted": *name, "directory": absDir})
	default:
		return errors.New("未知快照操作")
	}
}
