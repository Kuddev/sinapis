package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/vm"
)

// RecoveryOptions describes a temporary, headless engine owned by the daemon.
// Prepare runs while the normal VM disk lock is held, before the engine starts.
type RecoveryOptions struct {
	Spec    vm.Spec
	LogPath string
	Prepare func(context.Context) error
	// Finish runs after a successful engine exit, while the disk is still locked.
	Finish func(context.Context) error
}

// RunRecovery keeps the selected bundle locked through preparation, recovery and
// engine exit. The callback receives this engine's private VUSB endpoint.
func RunRecovery(ctx context.Context, o RecoveryOptions, run func(context.Context, string) error) error {
	return runRecovery(ctx, o, run, engine.NativeCommand)
}

func runRecovery(ctx context.Context, o RecoveryOptions, run func(context.Context, string) error, command func(vm.Spec, engine.NativeOptions) (*exec.Cmd, error)) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if o.Spec.Engine != "sinapis-ios" || !filepath.IsAbs(o.LogPath) || run == nil {
		return errors.New("recovery requires a native VM, absolute log path and operation")
	}
	if err := engine.Validate(o.Spec); err != nil {
		return err
	}
	owner, err := filelock.AcquireForEngine(filepath.Join(o.Spec.Directory, ".sinapis-owner.lock"))
	if err != nil {
		return err
	}
	defer owner.Close()
	interrupted, err := vm.CheckInterruptedRun(ctx, o.Spec)
	if err != nil {
		return fmt.Errorf("上次运行中断，磁盘检查未通过，已停止恢复准备：%w", err)
	}
	qmp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer qmp.Close()
	usb, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer usb.Close()
	endpoint := "tcp://" + qmp.Addr().String()
	cmd, err := command(o.Spec, engine.NativeOptions{QMP: endpoint, USBTransport: usb.Addr().String(), Headless: true})
	if err != nil {
		return err
	}
	cmd.Args = append(cmd.Args, "-serial", "stdio", "-monitor", "none")
	cmd.WaitDelay = 2 * time.Second
	log, err := os.OpenFile(o.LogPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	output := &recoveryLog{writer: log, remaining: 8 << 20}
	cmd.Stdout, cmd.Stderr = output, output
	releaseToken, err := restrictEngine(cmd)
	if err != nil {
		return err
	}
	defer releaseToken()
	if o.Prepare != nil {
		if err := o.Prepare(ctx); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := vm.MarkNativeRun(o.Spec, interrupted); err != nil {
		return fmt.Errorf("无法保存恢复引擎启动前的磁盘记录：%w", err)
	}
	qmp.Close()
	usb.Close()
	if err := startOwned(cmd, owner); err != nil {
		if !interrupted {
			err = errors.Join(err, vm.FinishNativeRun(o.Spec.Directory))
		}
		return err
	}
	releaseOwner, err := bindProcessOwner(cmd)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return err
	}
	defer releaseOwner()
	operation, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	done := make(chan struct{})
	var exitErr error // published by closing done
	go func() {
		exitErr = cmd.Wait()
		err := exitErr
		if err == nil {
			err = errors.New("recovery engine exited")
		}
		cancel(fmt.Errorf("recovery engine (%s): %w", o.LogPath, err))
		close(done)
	}()
	stopCancellation := context.AfterFunc(ctx, func() { _ = cmd.Process.Kill() })
	defer stopCancellation()
	defer func() {
		// A successful restore must flush the engine's block devices before its
		// completion receipt permits the next stage to use them.
		var shutdownErr error
		if result == nil {
			shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
			shutdownErr = engine.Quit(shutdown, endpoint)
			stop()
		} else {
			_ = cmd.Process.Kill()
		}
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			_ = cmd.Process.Kill()
			<-done
			result = errors.Join(result, errors.New("recovery engine did not exit after shutdown"))
		}
		// QEMU can close its monitor before delivering the quit reply. Only a
		// clean process exit confirms that shutdown still flushed the disks;
		// timeouts and explicit QMP errors remain failures.
		var networkErr *net.OpError
		if exitErr == nil && (errors.Is(shutdownErr, io.EOF) ||
			(errors.As(shutdownErr, &networkErr) && !networkErr.Timeout())) {
			shutdownErr = nil
		}
		result = errors.Join(result, shutdownErr, exitErr, ctx.Err())
		if result == nil && o.Finish != nil {
			result = o.Finish(ctx)
		}
		if result == nil {
			result = vm.FinishNativeRun(o.Spec.Directory)
		}
	}()
	ready, stop := context.WithTimeout(operation, time.Minute)
	defer stop()
	for {
		if _, err := engine.QueryState(ready, endpoint); err == nil {
			break
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ready.Done():
			timer.Stop()
			return context.Cause(ready)
		case <-timer.C:
		}
	}
	err = run(operation, usb.Addr().String())
	if err != nil && operation.Err() != nil {
		return errors.Join(err, context.Cause(operation))
	}
	return err
}

// Continue draining diagnostics after the cap so a noisy engine cannot block.
type recoveryLog struct {
	mu        sync.Mutex
	writer    io.Writer
	remaining int
}

func (w *recoveryLog) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := min(w.remaining, len(p))
	if n > 0 {
		if _, err := w.writer.Write(p[:n]); err != nil {
			return 0, err
		}
		w.remaining -= n
	}
	return len(p), nil
}
