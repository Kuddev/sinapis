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

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func stoppedDevice(ctx context.Context, client *apiv1.Client, id string) (uiapi.Device, error) {
	result, err := client.Run(ctx, uiapi.Request{Action: "refresh"}, nil)
	if err != nil {
		return uiapi.Device{}, err
	}
	if result.Snapshot != nil {
		for _, device := range result.Snapshot.Devices {
			if device.ID == id {
				if device.State != "stopped" && device.State != "failed" {
					return uiapi.Device{}, errors.New("离线磁盘操作需要先停止设备")
				}
				if !filepath.IsAbs(device.Directory) {
					return uiapi.Device{}, errors.New("设备目录无效")
				}
				return device, nil
			}
		}
	}
	return uiapi.Device{}, errors.New("未找到匹配的设备 ID")
}

func runVMCompact(ctx context.Context, args []string, out, errOut io.Writer) error {
	flags := flag.NewFlagSet("vm compact", flag.ContinueOnError)
	flags.SetOutput(errOut)
	root := flags.String("data-dir", "", "资料库与 daemon 数据目录")
	noStart := flags.Bool("no-start", false, "只连接已有 daemon")
	dir := flags.String("directory", "", "已停止的设备目录")
	runtimeDir := flags.String("runtime", "", "包含 qemu-img 的运行时目录")
	var policy vm.CompactPolicy
	flags.StringVar(&policy.Codec, "compression", "zstd", "zstd、zlib 或仅稀疏化 sparse")
	flags.BoolVar(&policy.EstimateOnly, "estimate", false, "仅预估可节省字节数，保留原写层")
	flags.Func("min-savings-bytes", "预估或实际节省低于此字节数时跳过，默认 0", func(value string) error {
		n, err := strconv.ParseUint(value, 10, 63)
		if err != nil {
			return errors.New("最小节省字节数需要非负十进制整数")
		}
		policy.MinSavingsBytes = int64(n)
		return nil
	})
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if (*dir == "" && flags.NArg() != 1) || (*dir != "" && flags.NArg() != 0) {
		return errors.New("vm compact 需要 --directory BUNDLE 或一个 VM_ID")
	}
	if err := policy.Validate(); err != nil {
		return err
	}
	if *dir == "" {
		request := uiapi.Request{Action: "vm.compact", ID: flags.Arg(0), Name: policy.OperationName()}
		if *runtimeDir != "" {
			abs, err := filepath.Abs(*runtimeDir)
			if err != nil {
				return err
			}
			request.Runtime = abs
		}
		client := apiv1.NewClient(*root)
		client.NoStart = *noStart
		defer client.Close()
		event, err := client.Run(ctx, request, nil)
		if err != nil {
			return err
		}
		var result vm.CompactResult
		if err := json.Unmarshal(event.ResultJSON, &result); err != nil || !result.ValidFor(policy) {
			return errors.New("daemon 磁盘瘦身缺少有效的结果")
		}
		return encode(out, result)
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	result, err := vm.CompactDiskWithPolicy(ctx, abs, policy, vm.SnapshotOptions{RuntimeDir: *runtimeDir})
	if err != nil {
		return err
	}
	return encode(out, result)
}

func runVMSnapshot(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法：sinapis vm snapshot create|list|restore|delete|clone|pack [--directory BUNDLE | VM_ID] [--name NAME | --warm-slot N]")
	}
	sub := args[0]
	flags := flag.NewFlagSet("vm snapshot "+sub, flag.ContinueOnError)
	flags.SetOutput(errOut)
	root := flags.String("data-dir", "", "资料库与 daemon 数据目录")
	noStart := flags.Bool("no-start", false, "只连接已有 daemon，不自动启动")
	directory := flags.String("directory", "", "已停止的设备目录")
	var cid uint32
	flags.Func("cid", "macOS 模板或克隆的目标 vsock CID，默认沿用源清单", func(value string) error {
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil || n < 3 || n >= 1<<32-1 || sub != "clone" && sub != "pack" {
			return errors.New("clone 或 pack 的 CID 必须介于 3 和 4294967294")
		}
		cid = uint32(n)
		return nil
	})
	target := flags.String("target", "", "同卷的新克隆或压缩模板目录")
	codec := flags.String("compression", "", "pack 的基盘压缩方式：zstd（默认）或 zlib")
	live := flags.Bool("live", false, "要求使用正在运行或已暂停设备的 QMP 热快照")
	slot := flags.String("warm-slot", "", "运行态预热快照池槽位 1 至 8，代替 --name")
	runtimeDir := flags.String("runtime", "", "包含 qemu-img 的引擎运行时目录（可选）")
	name := flags.String("name", "", "快照名称（仅限字母、数字、点、横杠与下划线）")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *codec != "" && sub != "pack" {
		return errors.New("--compression 仅用于 pack")
	}
	if sub == "clone" || sub == "pack" {
		if *directory == "" || *target == "" || *name == "" || *live || *slot != "" || flags.NArg() != 0 {
			return fmt.Errorf("用法：vm snapshot %s --directory BUNDLE --name NAME --target NEW_BUNDLE", sub)
		}
		var reset vm.SnapshotRecord
		var err error
		opts := vm.SnapshotOptions{RuntimeDir: *runtimeDir, TargetCID: cid}
		if sub == "pack" {
			reset, err = vm.PackSnapshot(ctx, *directory, *name, *target, *codec, opts)
		} else {
			reset, err = vm.CloneSnapshot(ctx, *directory, *name, *target, opts)
		}
		if err != nil {
			return err
		}
		return encode(out, reset)
	}
	if *target != "" {
		return errors.New("--target 仅用于 clone 或 pack")
	}
	switch sub {
	case "create", "list", "restore", "delete":
	default:
		return fmt.Errorf("未知快照操作：%s（支持 create|list|restore|delete）", sub)
	}
	if *slot != "" {
		if *name != "" || sub == "list" || *directory != "" || *runtimeDir != "" {
			return errors.New("--warm-slot 仅用于按 VM_ID 创建、恢复或删除预热快照，不可与 --name、--directory、--runtime 并用")
		}
		tag, err := vm.WarmTag(*slot)
		if err != nil {
			return err
		}
		*name, *live = tag, true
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
		matched, err := stoppedDevice(ctx, client, id)
		if err != nil {
			return err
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
