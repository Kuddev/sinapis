package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func runProvision(ctx context.Context, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("vm provision", flag.ContinueOnError)
	f.SetOutput(errOut)
	root := f.String("data-dir", "", "daemon 数据目录")
	inputs := f.String("inputs", "", "原生引擎与固件输入 JSON")
	directory := f.String("directory", "", "新 VM bundle 的绝对路径")
	name := f.String("name", "iPhone 16", "设备名称")
	version := f.String("version", "", "与输入清单一致的 iOS 版本")
	model := f.String("model", "iPhone17,3", "iPhone ProductType")
	cpu := f.Int("cpus", 4, "客体 CPU 数")
	memory := f.Int("memory-gib", 4, "客体内存 GiB")
	disk := f.Int("disk-gib", 64, "稀疏客体磁盘容量 GiB")
	scale := f.Int("scale", 0, "显示倍率 1、2 或 3；0 使用准备清单")
	cid := f.Uint("cid", 3, "唯一的客体 vsock CID")
	noStart := f.Bool("no-start", false, "只连接已有 daemon")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 0 || *directory == "" || *version == "" || uint64(*cid) >= 1<<32 {
		return errors.New("vm provision 需要 --directory、--version 和有效 CID")
	}
	if *scale < 0 || *scale > 3 {
		return errors.New("vm provision 的 --scale 必须为 0、1、2 或 3")
	}
	path, err := filepath.Abs(*directory)
	if err != nil {
		return err
	}
	inputPath := ""
	if *inputs != "" {
		inputPath, err = filepath.Abs(*inputs)
		if err != nil {
			return err
		}
	}
	request := uiapi.Request{Action: "provision", Engine: uiapi.NativeIOSEngine, System: "ios", Name: *name, Model: *model, Version: *version, Directory: path, Path: inputPath, GuestCID: uint32(*cid), Resources: uiapi.Resources{CPUs: *cpu, MemoryGiB: *memory, DiskGiB: *disk, DisplayScale: *scale}}
	client := apiv1.NewClient(*root)
	client.NoStart = *noStart
	defer client.Close()
	return apiClientRun(ctx, client, request, out, errOut)
}
