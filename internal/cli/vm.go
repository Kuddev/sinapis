package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/hostapp"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"google.golang.org/protobuf/encoding/protojson"
)

func runVM(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法：sinapis vm create|provision|start|stop|pause|resume|list|status|log|display-scale|display-stats|snapshot|compact|guest")
	}
	command := args[0]
	if command == "guest" {
		return runVMGuest(ctx, args[1:], out, errOut)
	}
	if command == "compact" {
		return runVMCompact(ctx, args[1:], out, errOut)
	}
	if command == "provision" {
		return runProvision(ctx, args[1:], out, errOut)
	}
	if command == "display-scale" {
		return runVMDisplayScale(ctx, args[1:], out, errOut)
	}
	if command == "display-stats" {
		return runDisplayStats(ctx, args[1:], out, errOut)
	}
	if command == "snapshot" {
		return runVMSnapshot(ctx, args[1:], out, errOut)
	}
	flags := flag.NewFlagSet("vm "+command, flag.ContinueOnError)
	flags.SetOutput(errOut)
	var unlock bool
	if command == "resume" {
		flags.BoolVar(&unlock, "unlock", false, "继续已暂停的原生 iOS 设备并请求解锁一次")
	}
	root := flags.String("data-dir", "", "资料库与 daemon 数据目录")
	force := flags.Bool("force", false, "允许内存低于 VM 加 2 GiB 时启动")
	warm := flags.String("warm-slot", "", "从预热快照槽位 1 至 8 启动，恢复该时刻的磁盘和内存")
	cold := flags.Bool("cold", false, "跳过预热快照，强制从关机状态冷启动")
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
	switch command {
	case "create", "list", "status", "start", "stop", "log", "pause", "resume":
	default:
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
	if *warm != "" && *cold {
		return errors.New("--warm-slot 与 --cold 不能同时使用")
	}
	if *cold {
		if command != "start" {
			return errors.New("--cold 仅适用于 start 命令")
		}
		request.Action = "start.cold"
	}
	if *warm != "" {
		if command != "start" || *force {
			return errors.New("--warm-slot 仅适用于非强制启动")
		}
		if _, err := vm.WarmTag(*warm); err != nil {
			return err
		}
		request.Action, request.Name = "start.warm", *warm
	}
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
	if command == "list" || command == "status" {
		request.Action = "refresh"
	}
	if command == "log" {
		request.Action = "logs"
	}
	client := apiv1.NewClient(*root)
	client.NoStart = *noStart
	defer client.Close()
	if unlock {
		if *force || *endpoint != "" || *cid != 3 {
			return errors.New("继续并解锁只能使用已登记的设备 ID")
		}
		if wantsJSON(ctx) {
			return apiClientRun(ctx, client, uiapi.Request{Action: "vm.guest.resume_unlock", ID: request.ID}, out, errOut)
		}
		return runResumeUnlock(ctx, client, request.ID, out, errOut)
	}
	if command == "status" && wantsJSON(ctx) {
		result, err := client.Execute(ctx, apiv1.Operation(request), nil)
		if err != nil {
			return err
		}
		for _, device := range result.GetSnapshot().GetVms() {
			if device.GetId() != request.ID {
				continue
			}
			data, err := protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}.Marshal(device)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, string(data))
			return err
		}
		return errors.New("daemon returned no matching VM")
	}
	if wantsJSON(ctx) {
		return apiClientRun(ctx, client, request, out, errOut)
	}
	result, err := client.Run(ctx, request, nil)
	if err != nil {
		if command == "stop" && len(result.ResultJSON) > 0 {
			writeStopRecoveryGuidance(errOut, result.ResultJSON)
		}
		return err
	}
	if command == "list" {
		if result.Snapshot == nil {
			return errors.New("daemon did not return a VM snapshot")
		}
		if result.Snapshot.Devices == nil {
			result.Snapshot.Devices = []uiapi.Device{}
		}
		records := make([]vmStatus, 0, len(result.Snapshot.Devices))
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
		if matched.System != "ios" {
			return errors.New("显示倍率仅适用于 iOS 设备")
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

type vmStatus struct {
	vm.Record
	AutoCompact            bool                      `json:"auto_compact"`
	LastIPASigningFallback *uiapi.IPASigningFallback `json:"last_ipa_signing_fallback,omitempty"`
}

func vmRecord(d uiapi.Device) vmStatus {
	shared, private := d.DiskUsage()
	r := vm.Record{
		MemoryBudget: d.MemoryBudget,
		Spec:         vm.Spec{ID: d.ID, Name: d.Name, Engine: d.Engine, System: d.System, Version: d.Version, Model: d.Model, Directory: d.Directory, Runtime: d.RuntimePath, CID: d.GuestCID, Endpoint: d.Endpoint, CPUs: d.Resources.CPUs, MemoryGiB: d.Resources.MemoryGiB, DiskGiB: d.Resources.DiskGiB, DisplayHz: d.DisplayHz},
		GuestReady:   d.Capabilities[uiapi.GuestReady].Available,
		Accelerator:  d.Accelerator,
		DiskUsage:    vm.DiskUsage{SharedBaseBytes: shared, PrivateLayerBytes: private},
		State:        d.State, Detail: d.Detail, Log: d.LogPath,
	}
	return vmStatus{Record: r, AutoCompact: d.AutoCompact, LastIPASigningFallback: d.LastIPASigningFallback}
}

func runResumeUnlock(ctx context.Context, client *apiv1.Client, id string, out, errOut io.Writer) error {
	event, err := client.Run(ctx, uiapi.Request{Action: "vm.guest.resume_unlock", ID: id}, nil)
	if len(event.ResultJSON) > 0 {
		writeResumeUnlockSummary(errOut, event.ResultJSON)
		if writeErr := encode(out, json.RawMessage(event.ResultJSON)); writeErr != nil {
			return writeErr
		}
	}
	return err
}

func writeResumeUnlockSummary(w io.Writer, raw []byte) {
	if w == nil || len(raw) == 0 {
		return
	}
	var status struct {
		Phase           string   `json:"phase"`
		Phases          []string `json:"phases"`
		FailureKind     string   `json:"failure_kind"`
		FailureReason   string   `json:"failure_reason"`
		UnlockConfirmed bool     `json:"unlock_confirmed"`
	}
	if json.Unmarshal(raw, &status) != nil || status.Phase == "" {
		return
	}
	if len(status.Phases) > 0 {
		fmt.Fprintf(w, "恢复解锁阶段：%s（当前：%s）\n", strings.Join(status.Phases, " -> "), status.Phase)
	} else {
		fmt.Fprintf(w, "恢复解锁当前阶段：%s\n", status.Phase)
	}
	if !status.UnlockConfirmed && (status.FailureKind != "" || status.FailureReason != "") {
		if status.FailureKind != "" && status.FailureReason != "" {
			fmt.Fprintf(w, "未确认解锁原因 [%s]：%s\n", status.FailureKind, status.FailureReason)
		} else if status.FailureKind != "" {
			fmt.Fprintf(w, "未确认解锁原因：%s\n", status.FailureKind)
		} else {
			fmt.Fprintf(w, "未确认解锁原因：%s\n", status.FailureReason)
		}
	}
}

func writeStopRecoveryGuidance(w io.Writer, raw []byte) {
	if w == nil || len(raw) == 0 {
		return
	}
	var outcome struct {
		StopState     string   `json:"stop_state"`
		Stage         string   `json:"stage"`
		RecoverySteps []string `json:"recovery_steps"`
	}
	if json.Unmarshal(raw, &outcome) != nil || outcome.StopState == "" {
		return
	}
	fmt.Fprintf(w, "停机状态 [%s]：%s\n", outcome.StopState, outcome.Stage)
	for i, step := range outcome.RecoverySteps {
		fmt.Fprintf(w, "  %d. %s\n", i+1, step)
	}
}
