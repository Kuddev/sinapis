package cli

import (
	"errors"
	"flag"
	"io"

	"github.com/Kuddev/sinapis/internal/store"
)

func runCache(args []string, out, errOut io.Writer) error {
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
	c, err := store.New(*root, "")
	if err != nil {
		return err
	}
	defer c.Close()
	if args[0] == "list" {
		entries, err := c.List()
		if err != nil {
			return err
		}
		return encode(out, entries)
	}
	if err := c.Remove(flags.Arg(0)); err != nil {
		return err
	}
	return encode(out, map[string]string{"removed": flags.Arg(0)})
}
