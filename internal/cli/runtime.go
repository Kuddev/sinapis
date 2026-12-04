package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/Kuddev/sinapis/internal/store"
	"github.com/Kuddev/sinapis/recipes"
)

func runRuntime(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 2 && args[0] == "recipe" && args[1] == "list" {
		list, err := recipes.List()
		if err != nil {
			return err
		}
		return encode(out, list)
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
	var recipe recipes.Recipe
	var err error
	if *file != "" {
		if flags.NArg() != 0 {
			return errors.New("--recipe 不能同时使用内置配方名")
		}
		recipe, err = recipes.ReadFile(*file)
	} else {
		if flags.NArg() != 1 {
			return errors.New("需要一个内置配方名或 --recipe FILE")
		}
		recipe, err = recipes.Get(flags.Arg(0))
	}
	if err != nil {
		return err
	}
	if *mirror != "" {
		if len(recipe.Artifacts) != 1 {
			return errors.New("--mirror 仅适用于单文件配方")
		}
		recipe.Artifacts[0].URLs = append([]string{*mirror}, recipe.Artifacts[0].URLs...)
	}
	cache, err := store.New(*root, *proxy)
	if err != nil {
		return err
	}
	defer cache.Close()
	var results []store.Result
	for _, a := range recipe.Artifacts {
		result, err := cache.Fetch(ctx, a, func(p store.Progress) { fmt.Fprintf(errOut, "%s %s %d/%d\n", p.ID, p.Stage, p.Bytes, p.Total) })
		if err != nil {
			return err
		}
		results = append(results, result)
	}
	return encode(out, results)
}
