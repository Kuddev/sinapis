//go:build linux || darwin

package apiv1

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func address(root string) (string, error) { return filepath.Join(root, "run", "sinapis.sock"), nil }
func Listen(root string) (net.Listener, error) {
	path, _ := address(root)
	if len(path) > 100 {
		return nil, errors.New("Sinapis socket path exceeds 100 bytes")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("Sinapis run directory must be private to its owner")
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("Sinapis socket path occupied by a non-socket")
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}
func dial(ctx context.Context, root string) (net.Conn, error) {
	path, _ := address(root)
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
