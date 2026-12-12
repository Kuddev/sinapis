package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/nativeios"
)

func runFetchCryptex(ctx context.Context, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("ios fetch-cryptex", flag.ContinueOnError)
	f.SetOutput(errOut)
	version := f.String("version", "", "目标 iOS 版本（26.6.2）")
	dir := f.String("directory", "", "补取到新目录，或只读核对已有 iPhone 恢复目录")
	timeout := f.Duration("timeout", 30*time.Minute, "下载及校验总超时")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 0 || *dir == "" || *version == "" || *timeout <= 0 {
		return errors.New("fetch-cryptex 需要 --version、--directory 和正数超时，不接受位置参数")
	}
	directory, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	var last time.Time
	result, err := nativeios.FetchCryptex(ctx, *version, directory, func(_ string, n, total int64) {
		if !wantsJSON(ctx) && (n == total || time.Since(last) >= time.Second) {
			fmt.Fprintf(errOut, "Cryptex %d / %d bytes\n", n, total)
			last = time.Now()
		}
	})
	if err != nil {
		return err
	}
	return encode(out, result)
}

func runCaptureOriginals(ctx context.Context, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("ios capture-originals", flag.ContinueOnError)
	f.SetOutput(errOut)
	vm := f.String("vm", "", "已停止的 23G90 设备目录")
	dir := f.String("directory", "", "存放原件的已有父目录")
	helper := f.String("apfs-helper", "", "原生 sinapis-apfs 助手")
	timeout := f.Duration("timeout", 2*time.Minute, "只读采集总超时")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 0 || *timeout <= 0 || *vm == "" || *dir == "" || *helper == "" {
		return errors.New("capture-originals 需要 --vm、--directory、--apfs-helper 和正数超时，不接受位置参数")
	}
	for _, value := range []*string{vm, dir, helper} {
		name, err := filepath.Abs(*value)
		if err != nil {
			return err
		}
		*value = name
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	result, err := nativeios.CaptureGuestOriginals(ctx, *vm, *dir, *helper)
	if err != nil {
		return err
	}
	return encode(out, result)
}

func runPayloadDelta(ctx context.Context, command string, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("ios "+command, flag.ContinueOnError)
	f.SetOutput(errOut)
	base := f.String("base", "", "接收端基础清单")
	timeout := f.Duration("timeout", 5*time.Minute, "处理及校验总超时")
	var dir, manifest, digest string
	export := command == "export-delta"
	if export {
		f.StringVar(&dir, "directory", "", "存放增量的已有父目录")
		f.StringVar(&manifest, "payload", "", "包含基础文件和新增文件的来源清单")
	} else {
		f.StringVar(&dir, "directory", "", "已传到基础清单旁的增量目录")
		f.StringVar(&manifest, "output", "", "与基础清单同目录的新清单")
		f.StringVar(&digest, "sha256", "", "导出时记录的 delta_sha256")
	}
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 0 || *timeout <= 0 || *base == "" || dir == "" || manifest == "" || (!export && digest == "") {
		return fmt.Errorf("%s 参数不完整、有位置参数或超时无效；运行 --help 查看用法", command)
	}
	for _, value := range []*string{base, &dir, &manifest} {
		name, err := filepath.Abs(*value)
		if err != nil {
			return err
		}
		*value = name
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	var result nativeios.PayloadDeltaResult
	var err error
	if export {
		result, err = nativeios.ExportPayloadDelta(ctx, *base, manifest, dir)
	} else {
		result, err = nativeios.ApplyPayloadDelta(ctx, *base, dir, digest, manifest)
	}
	if err != nil {
		return err
	}
	return encode(out, result)
}

func runVerifyArtifacts(ctx context.Context, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("ios verify-artifacts", flag.ContinueOnError)
	f.SetOutput(errOut)
	var a nativeios.InstallArtifacts
	f.StringVar(&a.TaskDirectory, "task-dir", "", "包含 firmware 的任务准备目录")
	f.StringVar(&a.PayloadManifest, "payload", "", "待核对的安装清单")
	f.StringVar(&a.RestoreDirectory, "restore-directory", "", "待核对的独立恢复目录")
	f.StringVar(&a.APFSHelper, "apfs-helper", "", "只读校验流式镜像的可信 APFS 助手")
	timeout := f.Duration("timeout", 5*time.Minute, "校验总超时")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 0 || *timeout <= 0 || a.TaskDirectory == "" || a.PayloadManifest == "" || a.RestoreDirectory == "" {
		return errors.New("verify-artifacts 需要 --task-dir、--payload、--restore-directory 和正数超时，不接受位置参数")
	}
	for _, value := range []*string{&a.TaskDirectory, &a.PayloadManifest, &a.RestoreDirectory, &a.APFSHelper} {
		if *value != "" {
			name, err := filepath.Abs(*value)
			if err != nil {
				return err
			}
			*value = name
		}
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	report, err := nativeios.VerifyInstallArtifacts(ctx, a)
	if err != nil {
		return err
	}
	return encode(out, report)
}

func runStageAgent(ctx context.Context, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("ios stage-agent", flag.ContinueOnError)
	f.SetOutput(errOut)
	var o nativeios.AgentStageOptions
	f.StringVar(&o.Resources, "resources", "", "VPhone-2.17.1.zip")
	f.StringVar(&o.Originals, "originals", "", "capture-originals 采集的 23G90 原件目录")
	f.StringVar(&o.Output, "output", "", "新基础清单文件")
	f.StringVar(&o.BaseManifest, "payload", "", "要合并的同目录基础清单")
	f.StringVar(&o.APFSHelper, "apfs-helper", "", "校验流式镜像来源的 sinapis-apfs")
	timeout := f.Duration("timeout", 5*time.Minute, "提取和校验总超时")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 0 || o.Resources == "" || o.Originals == "" || o.Output == "" || *timeout <= 0 {
		return errors.New("stage-agent 需要 --resources、--originals、--output 和正数超时，不接受位置参数")
	}
	for _, value := range []*string{&o.Resources, &o.Originals, &o.Output, &o.BaseManifest, &o.APFSHelper} {
		if *value != "" {
			name, err := filepath.Abs(*value)
			if err != nil {
				return err
			}
			*value = name
		}
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	result, err := nativeios.StageAgent(ctx, o)
	if err != nil {
		return err
	}
	return encode(out, result)
}

func runStageGraphics(ctx context.Context, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("ios stage-graphics", flag.ContinueOnError)
	f.SetOutput(errOut)
	var o nativeios.GraphicsOptions
	f.StringVar(&o.Image, "image", "", "cloudOS 23E5207q 原始 APFS 卷")
	f.StringVar(&o.Resources, "resources", "", "VPhone-2.17.1.zip")
	f.StringVar(&o.Helper, "apfs-helper", "", "原生 sinapis-apfs 助手")
	f.StringVar(&o.Directory, "directory", "", "存放待签名驱动包的已有父目录")
	f.StringVar(&o.Signer, "signer", "", "用于生成开发签名副本和清单的 rcodesign 0.29.0")
	f.StringVar(&o.BaseManifest, "payload", "", "同目录基础清单，合并需要 --signer")
	timeout := f.Duration("timeout", 5*time.Minute, "校验和提取总超时")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 0 || *timeout <= 0 {
		return errors.New("stage-graphics 不接受位置参数，timeout 必须大于 0")
	}
	if o.Image == "" || o.Resources == "" || o.Helper == "" || o.Directory == "" {
		return errors.New("stage-graphics 需要 --image、--resources、--apfs-helper 和 --directory")
	}
	for _, value := range []*string{&o.Image, &o.Resources, &o.Helper, &o.Directory, &o.Signer, &o.BaseManifest} {
		if *value == "" {
			continue
		}
		name, err := filepath.Abs(*value)
		if err != nil {
			return err
		}
		*value = name
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	result, err := nativeios.StageGraphics(ctx, o)
	if err != nil {
		return err
	}
	return encode(out, result)
}

func runExtractCryptex(ctx context.Context, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("ios extract-cryptex", flag.ContinueOnError)
	f.SetOutput(errOut)
	var o nativeios.CryptexExtractionOptions
	f.StringVar(&o.Kind, "kind", "", "23G90 镜像类型：app 或 system")
	f.StringVar(&o.Image, "image", "", "只读 APFS 镜像，不接受 AEA 容器")
	f.BoolVar(&o.Stream, "stream", false, "通过同卷硬链接直接读取镜像，不展开文件树")
	f.BoolVar(&o.Zstd, "zstd", false, "逐文件压缩大文件，安装时直接解压，不能与 --stream 同用")
	f.StringVar(&o.Helper, "apfs-helper", "", "支持目录读取的 sinapis-apfs")
	f.StringVar(&o.Output, "output", "", "新基础清单文件")
	f.StringVar(&o.SHA256, "sha256", "", "额外核对原始 APFS 的 SHA-256（两种镜像均内置摘要）")
	f.StringVar(&o.BaseManifest, "payload", "", "要合并的同目录已有基础清单")
	f.StringVar(&o.ReplaceLink, "replace-link", "", "恢复盘上已核实的 Cryptex 根链接原目标")
	timeout := f.Duration("timeout", 30*time.Minute, "提取及校验超时")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 0 || o.Kind == "" || o.Image == "" || o.Helper == "" || o.Output == "" || *timeout <= 0 {
		return errors.New("extract-cryptex 需要 --kind、--image、--apfs-helper、--output 和正数超时，不接受位置参数")
	}
	for _, name := range []*string{&o.Image, &o.Helper, &o.Output, &o.BaseManifest} {
		if *name != "" {
			absolute, err := filepath.Abs(*name)
			if err != nil {
				return err
			}
			*name = absolute
		}
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	result, err := nativeios.ExtractCryptex(ctx, o)
	if err != nil {
		return err
	}
	return encode(out, result)
}

func runPrepareGuest(ctx context.Context, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("ios prepare-guest", flag.ContinueOnError)
	f.SetOutput(errOut)
	var o nativeios.GuestPreparationOptions
	f.StringVar(&o.BaseManifest, "payload", "", "已提取、签名的 CFW 基础清单")
	f.StringVar(&o.Originals, "originals", "", "按 mnt1/mnt6 路径保存的客体原件目录")
	f.StringVar(&o.Helper, "firmware-helper", "", "支持 Preboot 和系统服务处理的原生固件助手")
	f.StringVar(&o.APFSHelper, "apfs-helper", "", "校验流式镜像来源的 sinapis-apfs")
	f.StringVar(&o.Donor, "donor", "", "原始 iPhone17,3 DeviceTree IM4P")
	f.StringVar(&o.Output, "output", "", "与基础清单同目录的新清单文件")
	timeout := f.Duration("timeout", 10*time.Minute, "本机准备总超时")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 0 || *timeout <= 0 {
		return errors.New("prepare-guest 不接受位置参数，timeout 必须大于 0")
	}
	if o.APFSHelper != "" {
		absolute, err := filepath.Abs(o.APFSHelper)
		if err != nil {
			return err
		}
		o.APFSHelper = absolute
	}
	for _, value := range []*string{&o.BaseManifest, &o.Originals, &o.Helper, &o.Donor, &o.Output} {
		if *value == "" {
			return errors.New("prepare-guest 需要 --payload、--originals、--firmware-helper、--donor 和 --output")
		}
		absolute, err := filepath.Abs(*value)
		if err != nil {
			return err
		}
		*value = absolute
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	result, err := nativeios.PrepareGuest(ctx, o, func(p iosbuild.FirmwareProgress) { fmt.Fprintln(errOut, p.Log) })
	if err != nil {
		return err
	}
	return encode(out, result)
}
