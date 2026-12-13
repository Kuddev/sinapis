package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"

	"github.com/Kuddev/sinapis/internal/mcp"
)

func runMCP(ctx context.Context, args []string, out, errOut io.Writer) error {
	flags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	flags.SetOutput(errOut)
	root := flags.String("data-dir", "", "资料库与 daemon 数据目录")
	noStart := flags.Bool("no-start", false, "只连接已有 daemon，不自动启动")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("mcp 不接受位置参数")
	}
	srv := mcp.NewServer(&mcp.LocalBackend{DataDir: *root, NoStart: *noStart})
	return srv.Serve(ctx, os.Stdin, out)
}
