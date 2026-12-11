package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"io"
	"path/filepath"
	"runtime"

	"github.com/Kuddev/sinapis/internal/hostapp"
)

func runVM(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法：sinapis vm create|start|stop|list|log|display-scale|snapshot")
	}
	command := args[0]
	if command == "provision" {
		return runProvision(ctx, args[1:], out, errOut)
	}
	if command == "display-scale" {
		return runVMDisplayScale(ctx, args[1:], out, errOut)
	}
	if command == "snapshot" {
		return runVMSnapshot(ctx, args[1:], out, errOut)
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

func runVMDisplayScale(ctx context.Context, args []string, out, errOut io.Writer) error {
	flags := flag.NewFlagSet("vm display-scale", flag.ContinueOnError)
	flags.SetOutput(errOut)
	root := flags.String("data-dir", "", "资料库与 daemon 数据目录")
	noStart := flags.Bool("no-start", false, "只连接已有 daemon，不自动启动")
	directory := flags.String("directory", "", "已停止的 iOS VM bundle 目录")
	scale := flags.Int("scale", 2, "显示缩放倍率（1=393x852, 2=786x1704, 3=1179x2556）")
	stopFirst := flags.Bool("stop", false, "若设备正在运行，先备份客体显示缩放缓存并优雅关机后再修改")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	targetDir := *directory
	var guestCacheBackup string
	if targetDir == "" {
		if flags.NArg() != 1 {
			return errors.New("vm display-scale 需要指定 --directory BUNDLE 或一个 VM_ID")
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
		if matched.State != "stopped" && matched.State != "failed" {
			if !*stopFirst {
				return fmt.Errorf("设备当前状态为 %s，请先停止虚拟机，或追加 --stop 自动备份客体显示缓存并关机后再切换", matched.State)
			}
			if matched.State == "running" && matched.Endpoint != "" {
				g, err := guest.New(matched.Endpoint)
				if err != nil {
					return fmt.Errorf("连接客体代理备份显示缓存失败：%w", err)
				}
				guestCacheBackup, err = g.BackupDisplayScaleCache(ctx)
				g.Close()
				if err != nil {
					return fmt.Errorf("备份客体 MobileGestalt 显示缓存失败：%w", err)
				}
			}
			if _, err := client.Run(ctx, uiapi.Request{Action: "stop", ID: matched.ID}, nil); err != nil {
				return fmt.Errorf("优雅停止虚拟机失败：%w", err)
			}
		}
		targetDir = matched.Directory
	} else if flags.NArg() != 0 {
		return errors.New("指定 --directory 时不接受额外位置参数")
	}
	absDir, err := filepath.Abs(targetDir)
	if err != nil {
		return err
	}
	updated, err := iosbuild.ConfigureBundleDisplayScale(absDir, *scale)
	if err != nil {
		return err
	}
	type displayScaleResponse struct {
		iosbuild.DisplayScaleUpdate
		GuestCacheBackup string `json:"guest_cache_backup,omitempty"`
		GuestCacheNote   string `json:"guest_cache_note,omitempty"`
	}
	reply := displayScaleResponse{DisplayScaleUpdate: updated, GuestCacheBackup: guestCacheBackup}
	if guestCacheBackup == "" && (updated.NVRAMChanged || updated.ResChanged) {
		reply.GuestCacheNote = "若该设备此前已启动过，请确保在切换前已清理客体 " + guest.MobileGestaltCachePath + " 以避免缩放错配"
	}
	return encode(out, reply)
}

func vmRecord(d uiapi.Device) vm.Record {
	return vm.Record{Spec: vm.Spec{ID: d.ID, Name: d.Name, Engine: d.Engine, System: d.System, Version: d.Version, Model: d.Model, Directory: d.Directory, Runtime: d.RuntimePath, CID: d.GuestCID, Endpoint: d.Endpoint, CPUs: d.Resources.CPUs, MemoryGiB: d.Resources.MemoryGiB, DiskGiB: d.Resources.DiskGiB}, State: d.State, Detail: d.Detail, Log: d.LogPath}
}
