// Package engine launches upstream tools as external processes.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/vm"
)

func regular(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("不是普通文件：%s", path)
	}
	return nil
}

func Validate(spec vm.Spec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	if spec.Engine == "sinapis-ios" {
		return validateNative(spec)
	}
	if spec.Engine == "vphone-cli" {
		if runtime.GOOS != "darwin" {
			return errors.New("vphone-cli VM 需要 macOS 宿主；Linux / WSL 请使用 vphone-linux")
		}
		return regular(spec.Runtime)
	}
	if runtime.GOOS != "linux" {
		return errors.New("vphone-linux 必须在 Linux / WSL 内管理；Windows 中请使用随包附带的 WSL helper")
	}
	for _, p := range []string{filepath.Join(spec.Runtime, "run-vphone.sh"), filepath.Join(spec.Runtime, "qemu", "build", "qemu-system-aarch64"), filepath.Join(spec.Directory, "Disk.img"), filepath.Join(spec.Directory, "nvram.bin"), filepath.Join(spec.Directory, "ecid")} {
		if err := regular(p); err != nil {
			return fmt.Errorf("运行时或 VM 文件不完整：%w", err)
		}
	}
	return nil
}

func Command(spec vm.Spec, qmp string) (*exec.Cmd, error) {
	if err := Validate(spec); err != nil {
		return nil, err
	}
	if spec.Engine == "sinapis-ios" {
		return NativeCommand(spec, NativeOptions{QMP: qmp})
	}
	if spec.Engine == "vphone-cli" {
		// The upstream library is the parent directory of the VM's bundle.
		return exec.Command(spec.Runtime, "vm", "launch", "-l", filepath.Dir(spec.Directory), filepath.Base(spec.Directory)), nil
	}
	cmd := exec.Command("bash", filepath.Join(spec.Runtime, "run-vphone.sh"), spec.Directory, "-qmp", "unix:"+qmp+",server=on,wait=off")
	cmd.Dir = spec.Runtime
	cmd.Env = append(os.Environ(), "CID="+strconv.FormatUint(uint64(spec.CID), 10), "GFX=1", "WINDOW=1", "TOOLBAR=0", "VSOCK=vhost", "REIMS_VGPU_WINDOW_TITLE=Sinapis · "+spec.Name)
	return cmd, nil
}

// Shutdown requests a guest shutdown. It does not kill a PID or signal unrelated VMs.
func Shutdown(ctx context.Context, spec vm.Spec) error {
	if spec.Engine == "vphone-cli" {
		return exec.CommandContext(ctx, spec.Runtime, "vm", "stop", "-l", filepath.Dir(spec.Directory), filepath.Base(spec.Directory)).Run()
	}
	endpoint := spec.Endpoint
	if endpoint == "" {
		endpoint = fmt.Sprintf("vsock://%d:1339", spec.CID)
	}
	client, err := guest.New(endpoint)
	if err != nil {
		return err
	}
	defer client.Close()
	_, err = client.RPC(ctx, "system.shutdown", map[string]bool{"force": true})
	return err
}

// PowerDown uses ACPI's normal guest shutdown request, not QMP quit.
func PowerDown(ctx context.Context, path string) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline := time.Now().Add(5 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	conn.SetDeadline(deadline)
	decoder, encoder := json.NewDecoder(conn), json.NewEncoder(conn)
	var greeting map[string]json.RawMessage
	if err := decoder.Decode(&greeting); err != nil {
		return err
	}
	if _, ok := greeting["QMP"]; !ok {
		return errors.New("控制通道没有返回 QMP greeting")
	}
	for _, command := range []string{"qmp_capabilities", "system_powerdown"} {
		if err := encoder.Encode(map[string]string{"execute": command}); err != nil {
			return err
		}
		for {
			var response map[string]json.RawMessage
			if err := decoder.Decode(&response); err != nil {
				return err
			}
			if raw, ok := response["error"]; ok {
				return fmt.Errorf("QMP %s：%s", command, raw)
			}
			if _, ok := response["return"]; ok {
				break
			}
		}
	}
	return nil
}
