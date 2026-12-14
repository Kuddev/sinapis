package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func runProvision(ctx context.Context, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("vm provision", flag.ContinueOnError)
	f.SetOutput(errOut)
	root := f.String("data-dir", "", "daemon 数据目录")
	system := f.String("system", "ios", "ios 或 macos-arm64")
	ipsw := f.String("ipsw", "", "macos-arm64 本地恢复包，创建空白 UEFI 设备")
	dry := f.Bool("dry-run", false, "查看 macos-arm64 配方，提供完整参数时由 daemon 预检输入，不创建任务")
	inputs := f.String("inputs", "", "原生输入 JSON，macos-arm64 需 schema=1、ipsw、build、cache_dir、shared_base_dir，可设 initial_write_bytes")
	template := f.String("template", "", "已停机的压缩模板目录，使用 clean 冷快照")
	runtimeDir := f.String("runtime", "", "原生引擎目录，macos-arm64 需包含 QEMU_EFI.fd")
	directory := f.String("directory", "", "新 VM bundle 的绝对路径")
	name := f.String("name", "iPhone 16", "设备名称")
	version := f.String("version", "", "与输入清单一致的系统版本")
	model := f.String("model", "iPhone17,3", "ProductType，macos-arm64 默认 VirtualMac2,1")
	cpu := f.Int("cpus", 4, "客体 CPU 数")
	memory := f.Int("memory-gib", 4, "客体内存 GiB")
	disk := f.Int("disk-gib", 64, "稀疏客体磁盘容量 GiB")
	scale := f.Int("scale", 0, "显示倍率 1、2 或 3；0 使用准备清单")
	cid := f.Uint("cid", 3, "唯一的客体 vsock CID")
	noStart := f.Bool("no-start", false, "只连接已有 daemon")
	wait := f.Duration("wait", 0, "等待准备任务结束并输出分步计时，例如 4h")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *scale != 0 && (*system != "ios" || *template != "") {
		return errors.New("--scale 仅用于从固件新建 iOS 设备")
	}
	switch *system {
	case provision.MacOSARM64:
		if *template != "" || (*dry && *wait != 0) {
			return errors.New("macos-arm64 不接受 --template，--dry-run 不可与 --wait 并用")
		}
		if *dry && f.NArg() == 0 && *directory == "" && *version == "" && *ipsw == "" && *inputs == "" && *runtimeDir == "" {
			return encode(out, provision.MacRecipe())
		}
		if *runtimeDir == "" || (*ipsw == "") == (*inputs == "") {
			return errors.New("macos-arm64 需要 --runtime，--ipsw 或 --inputs 二选一")
		}
		explicit := map[string]bool{}
		f.Visit(func(flag *flag.Flag) { explicit[flag.Name] = true })
		if !explicit["name"] {
			*name = "Mac"
		}
		if !explicit["model"] {
			*model = "VirtualMac2,1"
		}
	case "ios":
		if *ipsw != "" || *dry {
			return errors.New("--ipsw 和 --dry-run 仅适用于 macos-arm64")
		}
	default:
		return errors.New("--system 应为 ios 或 macos-arm64")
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
	request := uiapi.Request{Action: "provision", Engine: uiapi.NativeIOSEngine, System: *system, Name: *name, Model: *model, Version: *version, Directory: path, Path: inputPath, GuestCID: uint32(*cid), Resources: uiapi.Resources{CPUs: *cpu, MemoryGiB: *memory, DiskGiB: *disk, DisplayScale: *scale}}
	if *system == provision.MacOSARM64 {
		if *dry {
			request.Action = "provision.plan"
		}
		if *ipsw != "" {
			if request.Path, err = filepath.Abs(*ipsw); err != nil {
				return err
			}
		}
		if provision.MacBundle(request) != (*inputs != "") {
			return errors.New("离线描述文件须为 .json 并使用 --inputs，恢复包使用 --ipsw")
		}
		if request.Runtime, err = filepath.Abs(*runtimeDir); err != nil {
			return err
		}
		if err := provision.ValidateMacRequest(request); err != nil {
			return err
		}
	} else if *template != "" || *runtimeDir != "" {
		if *template == "" || *runtimeDir == "" || *inputs != "" {
			return errors.New("模板置备须同时指定 --template 和 --runtime，不可与 --inputs 并用")
		}
		request.Action = "provision.template"
		if request.Path, err = filepath.Abs(*template); err != nil {
			return err
		}
		if request.Runtime, err = filepath.Abs(*runtimeDir); err != nil {
			return err
		}
		base, err := vm.FindDiskBase(request.Path)
		if err != nil {
			return err
		}
		if base.Name != vm.PackedBase || base.VirtualBytes%(1<<30) != 0 {
			return errors.New("需要由 vm snapshot pack 生成、容量为整 GiB 的模板")
		}
		request.Resources.DiskGiB = int(base.VirtualBytes >> 30)
		f.Visit(func(option *flag.Flag) {
			if option.Name == "disk-gib" && *disk != request.Resources.DiskGiB {
				err = errors.New("不能通过 --disk-gib 改变模板容量")
			}
		})
		if err != nil {
			return err
		}
	}
	client := apiv1.NewClient(*root)
	client.NoStart = *noStart
	defer client.Close()
	if *wait != 0 {
		return waitPreparation(ctx, client, request, *wait, out, errOut)
	}
	return apiClientRun(ctx, client, request, out, errOut)
}
