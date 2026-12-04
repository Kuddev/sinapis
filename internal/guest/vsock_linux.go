//go:build linux

package guest

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

type vsockAddress struct{ cid, port uint32 }

func (a vsockAddress) Network() string { return "vsock" }
func (a vsockAddress) String() string  { return fmt.Sprintf("%d:%d", a.cid, a.port) }

// os.File preserves the runtime poller for a nonblocking socket and implements
// deadlines. net.FileConn cannot portably wrap AF_VSOCK addresses.
type vsockConnection struct {
	*os.File
	local, remote vsockAddress
}

func (c *vsockConnection) LocalAddr() net.Addr  { return c.local }
func (c *vsockConnection) RemoteAddr() net.Addr { return c.remote }

func dialVSock(ctx context.Context, cid, port uint32) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("创建 vsock：%w；请在运行完整 VM 的 Linux / WSL 中执行", err)
	}
	owned := true
	defer func() {
		if owned {
			unix.Close(fd)
		}
	}()
	var buffer [8]byte
	binary.NativeEndian.PutUint64(buffer[:], 4<<20)
	// Linux vm_sockets.h defines MAX_SIZE=2 and SIZE=0, both with a u64 payload.
	for _, option := range []int{2, 0} {
		if err := unix.SetsockoptString(fd, unix.AF_VSOCK, option, string(buffer[:])); err != nil {
			return nil, fmt.Errorf("设置 vsock 发送缓冲区：%w", err)
		}
	}
	err = unix.Connect(fd, &unix.SockaddrVM{CID: cid, Port: port})
	if err != nil && !errors.Is(err, unix.EINPROGRESS) && !errors.Is(err, unix.EAGAIN) {
		return nil, fmt.Errorf("连接 vsock %d:%d：%w", cid, port, err)
	}
	if err != nil {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT}}
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			n, err := unix.Poll(fds, 100)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if n == 0 {
				continue
			}
			code, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ERROR)
			if err != nil {
				return nil, err
			}
			if code != 0 {
				return nil, fmt.Errorf("连接客体代理：%w", unix.Errno(code))
			}
			if fds[0].Revents&unix.POLLOUT == 0 {
				return nil, errors.New("vsock 连接在就绪前关闭")
			}
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	local := vsockAddress{}
	if addr, err := unix.Getsockname(fd); err == nil {
		if a, ok := addr.(*unix.SockaddrVM); ok {
			local = vsockAddress{a.CID, a.Port}
		}
	}
	f := os.NewFile(uintptr(fd), "sinapis-vsock")
	if f == nil {
		return nil, errors.New("无法创建 vsock 文件句柄")
	}
	owned = false
	// Fail early if this kernel/runtime cannot poll this socket's deadlines.
	if err := f.SetDeadline(time.Time{}); err != nil {
		f.Close()
		return nil, fmt.Errorf("vsock deadline 不可用：%w", err)
	}
	return &vsockConnection{File: f, local: local, remote: vsockAddress{cid, port}}, nil
}
