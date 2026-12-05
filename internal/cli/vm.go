package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"io"
	"path/filepath"
	"runtime"

	"github.com/Kuddev/sinapis/internal/hostapp"
)

func runVM(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法：sinapis vm create|start|stop|list|log")
	}
	command := args[0]
	if command == "provision" {
		return runProvision(ctx, args[1:], out, errOut)
	}
	flags := flag.NewFlagSet("vm "+command, flag.ContinueOnError)
	flags.SetOutput(errOut)
	root := flags.String("data-dir", "", "资料库与 daemon 数据目录")
	force := flags.Bool("force", false, "允许内存低于 VM 加 2 GiB 时启动")
	noStart := flags.Bool("no-start", false, "只连接已有 daemon，不自动启动")
	name := flags.String("name", "iOS", "设备名称")
	directory := flags.String("directory", "", "已有完整 iOS VM bundle 的目录")
	runtimePath := flags.String("runtime", "", "原生引擎或 vphone-linux 目录，或 vphone-cli 可执行文件")
	defaultEngine := "sinapis-ios"
	if runtime.GOOS == "darwin" {
		defaultEngine = "vphone-cli"
	}
	engine := flags.String("engine", defaultEngine, "sinapis-ios / vphone-linux / vphone-cli")
	cpus := flags.Int("cpus", 4, "登记 VM 的客体 CPU 数")
	memory := flags.Int("memory-gib", 4, "登记 VM 的客体内存 GiB")
	disk := flags.Int("disk-gib", 64, "登记 VM 的客体磁盘 GiB")
	endpoint := flags.String("endpoint", "", "宿主连接客体的vsock或回环HTTP地址")
	cid := flags.Uint("cid", 3, "唯一的客体 vsock CID")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if command != "create" && command != "list" && command != "start" && command != "stop" && command != "log" && command != "pause" && command != "resume" {
		return errors.New("未知 VM 操作")
	}
	if (command == "create" || command == "list") && flags.NArg() != 0 {
		return errors.New("此操作不接受位置参数")
	}
	if command != "create" && command != "list" && flags.NArg() != 1 {
		return errors.New("操作需要一个 VM id")
	}
	if command == "create" && (*directory == "" || *runtimePath == "" || uint64(*cid) >= 1<<32) {
		return errors.New("vm create 需要 --directory、--runtime 和有效 CID；只登记已有 VM，不创建固件")
	}
	request := uiapi.Request{Force: *force, Action: command, ID: flags.Arg(0), Engine: *engine, Name: *name, GuestCID: uint32(*cid), Endpoint: *endpoint}
	if command == "create" {
		var err error
		request.Action = "register"
		request.System = "ios"
		request.Resources = uiapi.Resources{CPUs: *cpus, MemoryGiB: *memory, DiskGiB: *disk}
		request.Directory, err = filepath.Abs(*directory)
		if err != nil {
			return err
		}
		request.Runtime, err = filepath.Abs(*runtimePath)
		if err != nil {
			return err
		}
	}
	if command == "list" {
		request.Action = "refresh"
	}
	if command == "log" {
		request.Action = "logs"
	}
	client := apiv1.NewClient(*root)
	client.NoStart = *noStart
	defer client.Close()
	if wantsJSON(ctx) {
		return apiClientRun(ctx, client, request, out, errOut)
	}
	result, err := client.Run(ctx, request, nil)
	if err != nil {
		return err
	}
	if command == "list" {
		if result.Snapshot == nil {
			return errors.New("daemon did not return a VM snapshot")
		}
		if result.Snapshot.Devices == nil {
			result.Snapshot.Devices = []uiapi.Device{}
		}
		records := make([]vm.Record, 0, len(result.Snapshot.Devices))
		for _, device := range result.Snapshot.Devices {
			records = append(records, vmRecord(device))
		}
		return encode(out, records)
	}
	if command == "log" {
		if result.Task != nil {
			for _, line := range result.Task.Logs {
				if _, err = fmt.Fprintln(out, line.Text); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if result.Snapshot != nil {
		for _, device := range result.Snapshot.Devices {
			if device.ID == request.ID || (command == "create" && device.Name == request.Name) {
				if command == "create" {
					return encode(out, vmRecord(device).Spec)
				}
				return encode(out, vmRecord(device))
			}
		}
	}
	return errors.New("daemon returned no matching VM")

}

func runDaemon(ctx context.Context, args []string, errOut io.Writer) error {
	flags := flag.NewFlagSet("daemon", flag.ContinueOnError)
	flags.SetOutput(errOut)
	root := flags.String("data-dir", "", "数据目录")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("daemon 不接受位置参数")
	}
	return hostapp.Serve(ctx, *root)
}

func vmRecord(d uiapi.Device) vm.Record {
	return vm.Record{Spec: vm.Spec{ID: d.ID, Name: d.Name, Engine: d.Engine, System: d.System, Version: d.Version, Model: d.Model, Directory: d.Directory, Runtime: d.RuntimePath, CID: d.GuestCID, Endpoint: d.Endpoint, CPUs: d.Resources.CPUs, MemoryGiB: d.Resources.MemoryGiB, DiskGiB: d.Resources.DiskGiB}, State: d.State, Detail: d.Detail, Log: d.LogPath}
}
