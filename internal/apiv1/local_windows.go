//go:build windows

package apiv1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func address(root string) (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(strings.ToLower(root)))
	return `\\.\pipe\sinapis-` + user.User.Sid.String() + "-" + hex.EncodeToString(hash[:16]), nil
}
func Listen(root string) (net.Listener, error) {
	path, err := address(root)
	if err != nil {
		return nil, err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + user.User.Sid.String() + ")", InputBufferSize: 64 << 10, OutputBufferSize: 64 << 10})
}
func dial(ctx context.Context, root string) (net.Conn, error) {
	path, err := address(root)
	if err != nil {
		return nil, err
	}
	return winio.DialPipeContext(ctx, path)
}
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS, HideWindow: true}
}
