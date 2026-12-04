package cli

import (
	"context"
	"errors"
	"flag"
	"io"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

func runRuntime(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 2 && args[0] == "recipe" && args[1] == "list" {
		return apiRun(ctx, "", uiapi.Request{Action: "recipe.list"}, out, errOut)
	}
	if len(args) < 2 || args[0] != "runtime" || args[1] != "fetch" {
		return errors.New("用法：sinapis runtime fetch [--recipe FILE | 内置配方名] [--cache DIR] [--proxy URL] [--mirror URL]")
	}
	flags := flag.NewFlagSet("runtime fetch", flag.ContinueOnError)
	flags.SetOutput(errOut)
	file := flags.String("recipe", "", "自定义 TOML 配方")
	root := flags.String("cache", "", "下载缓存目录")
	proxy := flags.String("proxy", "", "HTTP(S) / SOCKS5 代理；默认读取代理环境变量")
	mirror := flags.String("mirror", "", "单文件配方的优先镜像 URL，仍使用原始校验值")
	if err := flags.Parse(args[2:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *file != "" && flags.NArg() != 0 {
		return errors.New("--recipe 不能同时使用内置配方名")
	}
	if *file == "" && flags.NArg() != 1 {
		return errors.New("需要一个内置配方名或 --recipe FILE")
	}
	return apiRun(ctx, "", uiapi.Request{Action: "runtime.fetch", ID: flags.Arg(0), Path: *file, CacheDir: *root, Proxy: *proxy, Mirror: *mirror}, out, errOut)
}
