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

func pipeEndpoint(root string) (path, sid string, err error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", "", err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", "", err
	}
	sid = user.User.Sid.String()
	hash := sha256.Sum256([]byte(strings.ToLower(root)))
	return `\\.\pipe\sinapis-` + sid + "-" + hex.EncodeToString(hash[:16]), sid, nil
}
func address(root string) (string, error) {
	path, _, err := pipeEndpoint(root)
	return path, err
}
func Listen(root string) (net.Listener, error) {
	path, sid, err := pipeEndpoint(root)
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")", InputBufferSize: 64 << 10, OutputBufferSize: 64 << 10})
}
func dialLocal(ctx context.Context, path string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, path)
}
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS, HideWindow: true}
}
