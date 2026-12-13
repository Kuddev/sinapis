package iosbuild

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// RamdiskSSH uses the selected VM's USBMux connection. The expected public
// host key comes from that VM's ramdisk preparation; it is never learned from
// an unverified network response or shared with another VM.
type RamdiskSSHOptions struct {
	ECID     uint64
	Dial     func(context.Context) (net.Conn, error)
	HostKey  ssh.PublicKey
	Password string
}

type RamdiskSSH struct {
	client *ssh.Client
	stop   func() bool
}

func ConnectRamdiskSSH(ctx context.Context, o RamdiskSSHOptions) (*RamdiskSSH, error) {
	if o.ECID == 0 || o.Dial == nil || o.HostKey == nil || o.Password == "" {
		return nil, errors.New("ramdisk SSH needs a VM identity, pinned host key and transport")
	}
	conn, err := o.Dial(ctx)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	deadline := time.Now().Add(30 * time.Second)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	conn.SetDeadline(deadline)
	config := &ssh.ClientConfig{User: "root", Auth: []ssh.AuthMethod{ssh.Password(o.Password)}, HostKeyCallback: ssh.FixedHostKey(o.HostKey)}
	client, chans, requests, err := ssh.NewClientConn(conn, fmt.Sprintf("sinapis-ramdisk-%x", o.ECID), config)
	if err != nil {
		stop()
		conn.Close()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	return &RamdiskSSH{client: ssh.NewClient(client, chans, requests), stop: stop}, nil
}

func (r *RamdiskSSH) Close() error { r.stop(); return r.client.Close() }

// SSH has no cancellation message for a pending channel open or exec request.
// Close the transport if the peer stops acknowledging either operation.
func (r *RamdiskSSH) newSession(ctx context.Context) (*ssh.Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { r.client.Close() })
	defer stop()
	session, err := r.client.NewSession()
	if ctx.Err() != nil {
		if session != nil {
			session.Close()
		}
		return nil, ctx.Err()
	}
	return session, err
}

func (r *RamdiskSSH) startSession(ctx context.Context, session *ssh.Session, command string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { r.client.Close() })
	defer stop()
	err := session.Start(command)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

type ramdiskPipe struct {
	net.Conn
	peer    net.Conn
	session *ssh.Session
	once    sync.Once
}

func (p *ramdiskPipe) Close() error {
	var err error
	p.once.Do(func() { err = p.Conn.Close(); p.peer.Close(); p.session.Close() })
	return err
}

// OpenSFTP runs the guest's SFTP server directly; Dropbear ramdisks do not
// provide the optional SSH subsystem. net.Pipe supplies cancellable deadlines
// without opening a host TCP port or installing a filesystem driver.
func (r *RamdiskSSH) OpenSFTP(ctx context.Context) (*SFTP, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	session, err := r.newSession(ctx)
	if err != nil {
		return nil, err
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		session.Close()
		return nil, err
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		session.Close()
		return nil, err
	}
	session.Stderr = io.Discard
	if err = r.startSession(ctx, session, SFTPServerCommand); err != nil {
		session.Close()
		return nil, err
	}
	local, peer := net.Pipe()
	pipe := &ramdiskPipe{Conn: local, peer: peer, session: session}
	go func() { io.Copy(stdin, peer); stdin.Close(); pipe.Close() }()
	go func() { io.Copy(peer, stdout); pipe.Close() }()
	return NewSFTP(ctx, pipe)
}

type boundedSSHOutput struct {
	mu       sync.Mutex
	data     bytes.Buffer
	overflow bool
}

func (b *boundedSSHOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := min(len(p), max(0, (4<<20)-b.data.Len()))
	b.data.Write(p[:n])
	b.overflow = b.overflow || n < len(p)
	return len(p), nil
}

func guestCommand(executable string, args []string) (string, error) {
	if !strings.HasPrefix(executable, "/") {
		return "", errors.New("guest executable must be an absolute path")
	}
	parts := make([]string, 0, len(args)+1)
	for _, arg := range append([]string{executable}, args...) {
		if strings.ContainsRune(arg, 0) {
			return "", errors.New("NUL in guest command")
		}
		parts = append(parts, "'"+strings.ReplaceAll(arg, "'", "'\"'\"'")+"'")
	}
	return strings.Join(parts, " "), nil
}

// Run preserves argument boundaries across SSH's exec command string. Cancel
// closes the command channel; an unresponsive peer also loses its transport.
func (r *RamdiskSSH) Run(ctx context.Context, executable string, args ...string) ([]byte, error) {
	command, err := guestCommand(executable, args)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	session, err := r.newSession(ctx)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	output := &boundedSSHOutput{}
	session.Stdout, session.Stderr = output, output
	if err = r.startSession(ctx, session, command); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- session.Wait() }()
	select {
	case err = <-done:
	case <-ctx.Done():
		// Allow a cooperative peer to close just this channel. Bound the wait
		// so a dead SSH server cannot hold the installation lock indefinitely.
		stop := time.AfterFunc(time.Second, func() { r.client.Close() })
		session.Close()
		<-done
		stop.Stop()
	}
	err = errors.Join(err, ctx.Err())
	if output.overflow {
		err = errors.Join(err, errors.New("guest command output exceeded 4 MiB"))
	}
	return output.data.Bytes(), err
}
