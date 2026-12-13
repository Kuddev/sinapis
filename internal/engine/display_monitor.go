package engine

import (
	"errors"
	"os/exec"
)

// ConfigureDisplayMonitor reserves a separate QMP chardev for the long-lived
// F7 subscription. QEMU services one connection per socket chardev, so using
// the lifecycle monitor for display prevents savevm, loadvm and quit.
func ConfigureDisplayMonitor(cmd *exec.Cmd, endpoint string) error {
	network, address, err := monitorAddress(endpoint)
	if err != nil {
		return err
	}
	if network != "tcp" {
		return errors.New("显示通道只接受 TCP 回环地址")
	}
	chardev, err := localChardev("f7-qmp", address, true)
	if err != nil {
		return err
	}
	cmd.Args = append(cmd.Args, "-chardev", chardev, "-mon", "chardev=f7-qmp,mode=control")
	return nil
}
