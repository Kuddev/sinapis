package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"path/filepath"
	"runtime"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/vm"
)

func runVM(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法：sinapis vm create|start|stop|list|log")
	}
	command := args[0]
	flags := flag.NewFlagSet("vm "+command, flag.ContinueOnError)
	flags.SetOutput(errOut)
	root := flags.String("data-dir", "", "资料库与 daemon 数据目录")
	noStart := flags.Bool("no-start", false, "只连接已有 daemon，不自动启动")
	name := flags.String("name", "iOS", "设备名称")
	directory := flags.String("directory", "", "已有完整 iOS VM bundle 的目录")
	runtimePath := flags.String("runtime", "", "已构建 vphone-linux 的目录或 vphone-cli 可执行文件")
	defaultEngine := "vphone-linux"
	if runtime.GOOS == "darwin" {
		defaultEngine = "vphone-cli"
	}
	engine := flags.String("engine", defaultEngine, "vphone-linux / vphone-cli")
	endpoint := flags.String("endpoint", "", "宿主连接客体的vsock或回环HTTP地址")
	cid := flags.Uint("cid", 3, "唯一的客体 vsock CID")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if command != "create" && command != "list" && command != "start" && command != "stop" && command != "log" {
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
	client, err := daemon.NewClient(*root)
	if err != nil {
		return err
	}
	defer client.Close()
	if *noStart {
		if err := client.Health(ctx); err != nil {
			return err
		}
	} else if err := client.Ensure(ctx); err != nil {
		return err
	}
	switch command {
	case "list":
		result, err := client.List(ctx)
		if err != nil {
			return err
		}
		return encode(out, result)
	case "create":
		dir, err := filepath.Abs(*directory)
		if err != nil {
			return err
		}
		path, err := filepath.Abs(*runtimePath)
		if err != nil {
			return err
		}
		result, err := client.Create(ctx, vm.Spec{Name: *name, Directory: dir, Runtime: path, Engine: *engine, CID: uint32(*cid), Endpoint: *endpoint})
		if err != nil {
			return err
		}
		return encode(out, result)
	case "start":
		result, err := client.Start(ctx, flags.Arg(0))
		if err != nil {
			return err
		}
		return encode(out, result)
	case "stop":
		result, err := client.Stop(ctx, flags.Arg(0))
		if err != nil {
			return err
		}
		return encode(out, result)
	default:
		result, err := client.Log(ctx, flags.Arg(0))
		if err != nil {
			return err
		}
		_, err = io.WriteString(out, result)
		return err
	}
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
	return daemon.Serve(ctx, *root)
}
