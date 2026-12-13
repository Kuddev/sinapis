package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"time"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func runCrash(ctx context.Context, args []string, out, errOut io.Writer) error {
	flags := flag.NewFlagSet("ios crash", flag.ContinueOnError)
	flags.SetOutput(errOut)
	local := flags.String("file", "", "离线诊断本地 .ips 文件")
	endpoint := flags.String("endpoint", guest.DefaultEndpoint(), "vphoned 回环 HTTP 或 vsock 地址")
	id := flags.String("vm", "", "通过 daemon 诊断指定 iOS 设备内的报告")
	root := flags.String("data-dir", "", "daemon 数据目录")
	noStart := flags.Bool("no-start", false, "只连接已有 daemon")
	summary := flags.Bool("summary", false, "直连时只返回诊断摘要")
	timeout := flags.Duration("timeout", 90*time.Second, "操作总超时")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if *timeout <= 0 || set["file"] && (*local == "" || set["endpoint"] || set["vm"] || flags.NArg() != 0) ||
		!set["file"] && (flags.NArg() != 1 || flags.Arg(0) == "") ||
		set["vm"] && (*id == "" || set["endpoint"]) || !set["vm"] && (set["data-dir"] || set["no-start"]) {
		return errors.New("ios crash 需要选择本地 --file FILE、--vm ID REPORT 或直连 [--endpoint URL] REPORT，并指定正数超时")
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if *local != "" {
		d, err := localIPS(*local)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return encode(out, d)
	}
	if *id != "" {
		client := apiv1.NewClient(*root)
		client.NoStart = *noStart
		defer client.Close()
		e, err := client.Run(ctx, uiapi.Request{ID: *id, Action: "vm.guest.crash", Name: flags.Arg(0)}, nil)
		if err != nil {
			return err
		}
		var d ipa.CrashDiagnosis
		if json.Unmarshal(e.ResultJSON, &d) != nil || d.Cause == "" {
			return errors.New("daemon 缺少有效的崩溃诊断")
		}
		return encode(out, d)
	}
	c, err := guest.New(*endpoint)
	if err != nil {
		return err
	}
	defer c.Close()
	v, err := c.DiagnoseCrash(ctx, flags.Arg(0))
	if err != nil {
		return err
	}
	if *summary {
		return encode(out, v.Diagnosis)
	}
	// Preserve all original vphoned result fields for existing scripts.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(v.Report, &fields); err != nil {
		return err
	}
	fields["diagnosis"], err = json.Marshal(v.Diagnosis)
	if err != nil {
		return err
	}
	return encode(out, fields)
}

func localIPS(path string) (ipa.CrashDiagnosis, error) {
	var empty ipa.CrashDiagnosis
	st, err := os.Lstat(path)
	if err != nil {
		return empty, err
	}
	if !st.Mode().IsRegular() || st.Size() > ipa.MaxIPSBytes {
		return empty, errors.New("需要不超过 16 MiB 的普通 .ips 文件")
	}
	f, err := os.Open(path)
	if err != nil {
		return empty, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return empty, errors.New("报告文件已更换")
	}
	b, err := io.ReadAll(io.LimitReader(f, st.Size()+1))
	if err != nil {
		return empty, err
	}
	now, err := f.Stat()
	if err != nil || int64(len(b)) != st.Size() || !now.ModTime().Equal(st.ModTime()) {
		return empty, errors.New("读取期间报告发生变化")
	}
	return ipa.DiagnoseIPS(b)
}
