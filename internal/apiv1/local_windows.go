//go:build windows

package apiv1

import (
	"context"
	"net"
	"os/exec"
	"syscall"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func address(string) (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return `\\.\pipe\sinapis-` + user.User.Sid.String(), nil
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
