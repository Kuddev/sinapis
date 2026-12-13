//go:build linux || darwin

package guestagent

import (
	"fmt"
	"net"
	"os"

	"github.com/Kuddev/sinapis/internal/agentproto"
	"golang.org/x/sys/unix"
)

type vmAddr struct{ cid, port uint32 }

func (a vmAddr) Network() string { return "vsock" }
func (a vmAddr) String() string  { return fmt.Sprintf("%d:%d", a.cid, a.port) }

type socket struct {
	*os.File
	local, remote vmAddr
}

func (s *socket) LocalAddr() net.Addr  { return s.local }
func (s *socket) RemoteAddr() net.Addr { return s.remote }

type listener struct {
	*os.File
	addr vmAddr
}

func (l listener) Addr() net.Addr { return l.addr }

func pollable(fd int) (*os.File, error) {
	unix.CloseOnExec(fd)
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), "agent-vsock"), nil
}

// ListenVSock accepts only connections from the host. os.File preserves
// the runtime poller for AF_VSOCK, which net.FileListener cannot wrap.
func ListenVSock() (net.Listener, error) {
	return listenVSock(unix.VMADDR_CID_ANY)
}

func listenVSock(cid uint32) (net.Listener, error) {
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, err
	}
	f, err := pollable(fd)
	if err != nil {
		return nil, err
	}
	if err = unix.Bind(fd, &unix.SockaddrVM{CID: cid, Port: agentproto.Port}); err == nil {
		err = unix.Listen(fd, 16)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return listener{f, vmAddr{cid, agentproto.Port}}, nil
}

func (l listener) Accept() (net.Conn, error) {
	raw, err := l.SyscallConn()
	if err != nil {
		return nil, err
	}
	var fd int
	var peer unix.Sockaddr
	var acceptErr error
	for {
		err = raw.Read(func(s uintptr) bool {
			for {
				fd, peer, acceptErr = unix.Accept(int(s))
				if acceptErr != unix.EINTR {
					break
				}
			}
			return acceptErr != unix.EAGAIN && acceptErr != unix.EWOULDBLOCK
		})
		if err != nil {
			return nil, err
		}
		if acceptErr == unix.ECONNABORTED {
			continue
		}
		if acceptErr != nil {
			return nil, acceptErr
		}
		addr, ok := peer.(*unix.SockaddrVM)
		if !ok || addr.CID != unix.VMADDR_CID_HOST {
			unix.Close(fd)
			continue
		}
		f, err := pollable(fd)
		if err != nil {
			return nil, err
		}
		return &socket{f, l.addr, vmAddr{addr.CID, addr.Port}}, nil
	}
}
