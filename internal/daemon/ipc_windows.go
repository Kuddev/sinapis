//go:build windows

package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os/exec"
	"syscall"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func address(root string) string {
	hash := sha256.Sum256([]byte(root))
	return `\\.\pipe\sinapis-` + hex.EncodeToString(hash[:16])
}
func listen(root string) (net.Listener, func(), error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, nil, err
	}
	config := &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + user.User.Sid.String() + ")", MessageMode: false, InputBufferSize: 64 << 10, OutputBufferSize: 64 << 10}
	l, err := winio.ListenPipe(address(root), config)
	if err != nil {
		return nil, nil, err
	}
	return l, func() { l.Close() }, nil
}
func dial(ctx context.Context, root string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, address(root))
}
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS, HideWindow: true}
}
