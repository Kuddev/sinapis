package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Kuddev/sinapis/internal/ipa"
)

func runIPAPrepare(ctx context.Context, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("ipa prepare", flag.ContinueOnError)
	f.SetOutput(errOut)
	var opts ipa.Options
	output := f.String("output", "", "新的 IPA 路径")
	f.StringVar(&opts.Signer, "signer", "", "本地 rcodesign 0.29.0 绝对路径，按组件依赖顺序进行 ad-hoc 签名")
	f.BoolVar(&opts.StripIncompatible, "strip-incompatible", false, "移除与目标设备不兼容的应用扩展")
	ipaDeviceFlags(f, &opts)
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 1 {
		return errors.New("ipa prepare 需要一个源 IPA 文件")
	}
	if opts.Device.Family < 0 || opts.Device.Family > 2 {
		return errors.New("设备族应为 1 (iPhone) 或 2 (iPad)")
	}
	result, err := ipa.Prepare(ctx, f.Arg(0), *output, opts)
	if err != nil {
		return err
	}
	if result.RequiresResigning {
		fmt.Fprintln(errOut, "新归档需要重新签名后安装，源文件已保留。")
	}
	return encode(out, result)
}

func ipaDeviceFlags(f *flag.FlagSet, opts *ipa.Options) {
	f.IntVar(&opts.Device.Family, "device-family", 0, "目标设备族，1 为 iPhone，2 为 iPad")
	f.Func("require-bundle", "必须保留的嵌套组件标识，可重复指定", func(id string) error {
		if !ipa.ValidBundleID(id) {
			return errors.New("必需组件标识无效")
		}
		opts.RequiredBundles = append(opts.RequiredBundles, id)
		return nil
	})
	f.BoolVar(&opts.StripWatch, "strip-watch", false, "移除配套的 Watch 应用")
	f.StringVar(&opts.Device.Version, "ios-version", "", "目标 iOS 版本")
	opts.Device.Capabilities = make(map[string]bool)
	f.Func("capability", "设备能力 NAME=true 或 NAME=false，可重复指定", func(pair string) error {
		key, value, _ := strings.Cut(pair, "=")
		if key == "" || strings.ContainsAny(key, " \t\r\n") || (value != "true" && value != "false") {
			return errors.New("需要 NAME=true 或 NAME=false")
		}
		if _, exists := opts.Device.Capabilities[key]; exists {
			return fmt.Errorf("设备能力 %q 重复", key)
		}
		opts.Device.Capabilities[key] = value == "true"
		return nil
	})

}

func runIPAPlan(ctx context.Context, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("ipa inspect", flag.ContinueOnError)
	f.SetOutput(errOut)
	wantPlan := f.Bool("plan", true, "只读模拟兼容性修复步骤")
	opts := ipa.Options{StripIncompatible: true}
	ipaDeviceFlags(f, &opts)
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 1 || opts.Device.Family < 0 || opts.Device.Family > 2 {
		return errors.New("ipa inspect 需要一个 IPA，设备族应为 1 (iPhone) 或 2 (iPad)")
	}
	file, err := os.Open(f.Arg(0))
	if err != nil {
		return err
	}
	defer file.Close()
	info, plan, err := ipa.PlanFile(ctx, file, opts)
	if err != nil {
		return err
	}
	if !*wantPlan {
		return encode(out, info)
	}
	return encode(out, struct {
		ipa.Info
		Plan ipa.CompatibilityPlan `json:"compatibility_plan"`
	}{info, plan})
}
