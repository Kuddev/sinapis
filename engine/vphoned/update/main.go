// Command update verifies or updates the vphoned resident in a selected iOS VM.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
)

func main() {
	endpoint := flag.String("endpoint", "", "指定设备的 HTTP 回环地址或 vsock://CID:1339")
	update := flag.String("apply", "", "传入签名 vphoned 文件以更新原版 2.17.1，省略时只核验")
	app := flag.String("launch", "", "核验通过后只启动一次指定 bundle ID 并输出分段计时")
	flag.Parse()
	if *endpoint == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, *endpoint, *update, *app, os.Stdout)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, endpoint, update, app string, out io.Writer) error {
	if app != "" && !ipa.ValidBundleID(app) {
		return errors.New("无效的 bundle ID")
	}
	c, err := guest.New(endpoint)
	if err != nil {
		return err
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	var report struct {
		Runtime          guest.AgentRuntime  `json:"runtime"`
		Launch           *guest.LaunchResult `json:"launch,omitempty"`
		Timing           *guest.LaunchTiming `json:"timing,omitempty"`
		HostForegroundMS *int64              `json:"host_foreground_ms,omitempty"`
	}
	if update == "" {
		report.Runtime, err = c.VerifySinapisAgent(ctx)
	} else {
		info, statErr := os.Lstat(update)
		if statErr != nil || !info.Mode().IsRegular() || info.Size() != guest.SinapisVphonedSize {
			return errors.New("请传入原始签名 vphoned 可执行文件")
		}
		file, openErr := os.Open(update)
		if openErr != nil {
			return openErr
		}
		image, readErr := io.ReadAll(io.LimitReader(file, guest.SinapisVphonedSize+1))
		if err := errors.Join(readErr, file.Close()); err != nil {
			return err
		}
		report.Runtime, err = c.UpdateSinapisAgent(ctx, image)
	}
	if err == nil && app != "" {
		observed := guest.WithLaunchTiming(ctx, func(t guest.LaunchTiming) { report.Timing = &t })
		start := time.Now()
		r, launchErr := c.Launch(observed, app)
		report.Launch, err = &r, launchErr
		if err == nil && (report.Timing == nil || report.Timing.Guest == nil || report.Timing.Guest.StagesMS == nil) {
			err = errors.New("应用已启动，客体未返回有效分段计时")
		}
		if err == nil && !r.FrontmostVerified {
			err = waitForeground(ctx, c.Foreground, app, r.PID)
		}
		if err == nil {
			elapsed := time.Since(start).Milliseconds()
			current, checkErr := c.VerifySinapisAgent(ctx)
			switch {
			case checkErr != nil:
				err = checkErr
			case current.Instance != report.Runtime.Instance:
				err = errors.New("应用启动期间客体服务已切换，计时无效")
			default:
				report.HostForegroundMS = &elapsed
			}
		}
	}
	return errors.Join(err, json.NewEncoder(out).Encode(report))
}

// A cold launch can outlast icli's five-second observation. Preserve the
// original guest evidence and time late foreground separately on the host.
func waitForeground(ctx context.Context, read func(context.Context) (json.RawMessage, error), app string, pid int) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("未确认应用已进入前台：%w", ctx.Err())
		case <-time.After(time.Second):
		}
		probe, stop := context.WithTimeout(ctx, 6*time.Second)
		data, err := read(probe)
		stop()
		if err != nil {
			return fmt.Errorf("确认应用前台状态：%w", err)
		}
		var front struct {
			BundleID string `json:"bundle_id"`
			PID      int
			Verified bool
			Source   string
		}
		if err := json.Unmarshal(data, &front); err != nil {
			return err
		}
		if front.Verified && front.BundleID == app && strings.TrimSpace(front.Source) != "" {
			if front.PID != pid || pid <= 0 {
				return errors.New("前台应用 PID 与启动回执不匹配")
			}
			return nil
		}
	}
}
