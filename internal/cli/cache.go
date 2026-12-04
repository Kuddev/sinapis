package cli

import (
	"context"
	"errors"
	"flag"
	"io"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

func runCache(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 || (args[0] != "list" && args[0] != "remove") {
		return errors.New("用法：sinapis cache list|remove [--cache DIR] [SHA256]")
	}
	flags := flag.NewFlagSet("cache "+args[0], flag.ContinueOnError)
	flags.SetOutput(errOut)
	root := flags.String("cache", "", "下载缓存目录")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if args[0] == "list" && flags.NArg() != 0 || args[0] == "remove" && flags.NArg() != 1 {
		return errors.New("cache list 不接受位置参数；cache remove 需要一个 SHA256")
	}
	return apiRun(ctx, "", uiapi.Request{Action: "cache." + args[0], ID: flags.Arg(0), CacheDir: *root}, out, errOut)
}
