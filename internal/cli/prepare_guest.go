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

func runPrepareGuest(ctx context.Context, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("ios prepare-guest", flag.ContinueOnError)
	f.SetOutput(errOut)
	var o nativeios.GuestPreparationOptions
	f.StringVar(&o.BaseManifest, "payload", "", "已提取、签名的 CFW 基础清单")
	f.StringVar(&o.Originals, "originals", "", "按 mnt1/mnt6 路径保存的客体原件目录")
	f.StringVar(&o.Helper, "firmware-helper", "", "支持 Preboot 和系统服务处理的原生固件助手")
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
