//go:build linux || darwin

package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func address(root string) string { return filepath.Join(root, "daemon.sock") }
func listen(root string) (net.Listener, func(), error) {
	path := address(root)
	if len(path) > 100 {
		return nil, nil, errors.New("daemon socket 路径过长；请使用更短的数据目录")
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, nil, errors.New("daemon 路径已存在且不是 socket")
		}
		if err := os.Remove(path); err != nil {
			return nil, nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, nil, err
	}
	return l, func() { l.Close(); os.Remove(path) }, nil
}
func dial(ctx context.Context, root string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", address(root))
}
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
