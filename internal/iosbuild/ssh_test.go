package iosbuild

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func ramdiskSSHFixture(t *testing.T, handlers ...func(ssh.NewChannel, ssh.Conn)) RamdiskSSHOptions {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if meta.User() != "root" || string(password) != "test-only" {
			return nil, errors.New("bad authentication")
		}
		return nil, nil
	}}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		server, channels, requests, err := ssh.NewServerConn(conn, config)
		if err != nil {
			return
		}
		defer server.Close()
		go ssh.DiscardRequests(requests)
		for newChannel := range channels {
			if len(handlers) != 0 {
				handlers[0](newChannel, server)
				continue
			}
			channel, requests, err := newChannel.Accept()
			if err != nil {
				return
			}
			go func() {
				defer channel.Close()
				for request := range requests {
					if request.Type != "exec" {
						request.Reply(false, nil)
						continue
					}
					var payload struct{ Command string }
					if ssh.Unmarshal(request.Payload, &payload) != nil {
						request.Reply(false, nil)
						return
					}
					request.Reply(true, nil)
					switch payload.Command {
					case "/usr/libexec/sftp-server":
						var init [9]byte
						if _, err := io.ReadFull(channel, init[:]); err != nil {
							return
						}
						if binary.BigEndian.Uint32(init[:4]) != 5 || init[4] != 1 {
							return
						}
						init[4] = 2
						channel.Write(init[:])
						io.Copy(io.Discard, channel)
					case "'/wait'":
						for range requests {
						}
					default:
						io.WriteString(channel, payload.Command)
						channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
					}
					return
				}
			}()
		}
	}()
	return RamdiskSSHOptions{ECID: 123, Password: "test-only", HostKey: signer.PublicKey(), Dial: func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
	}}
}

func TestRamdiskSSHCancelsUnacknowledgedSessionRequests(t *testing.T) {
	for _, operation := range []string{"command", "sftp"} {
		for _, phase := range []string{"channel", "exec"} {
			t.Run(operation+"/"+phase, func(t *testing.T) {
				waiting := make(chan struct{})
				o := ramdiskSSHFixture(t, func(channel ssh.NewChannel, conn ssh.Conn) {
					if phase == "channel" {
						close(waiting)
						conn.Wait()
						return
					}
					opened, requests, err := channel.Accept()
					if err != nil {
						return
					}
					defer opened.Close()
					if _, ok := <-requests; ok {
						close(waiting)
						conn.Wait()
					}
				})
				client, err := ConnectRamdiskSSH(context.Background(), o)
				if err != nil {
					t.Fatal(err)
				}
				defer client.Close()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				done := make(chan error, 1)
				go func() {
					if operation == "command" {
						_, err := client.Run(ctx, "/bin/sync")
						done <- err
					} else {
						fs, err := client.OpenSFTP(ctx)
						if fs != nil {
							fs.Close()
						}
						done <- err
					}
				}()
				select {
				case <-waiting:
				case <-time.After(3 * time.Second):
					t.Fatal("SSH fixture did not receive request")
				}
				cancel()
				select {
				case err := <-done:
					if !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("cancelled operation remained blocked on SSH acknowledgement")
				}
			})
		}
	}
}

func TestRamdiskSSHCancelClosesTransportWhenCommandIgnoresChannelClose(t *testing.T) {
	waiting := make(chan struct{})
	o := ramdiskSSHFixture(t, func(channel ssh.NewChannel, conn ssh.Conn) {
		opened, requests, err := channel.Accept()
		if err != nil {
			return
		}
		defer opened.Close()
		if request, ok := <-requests; ok {
			request.Reply(true, nil)
			close(waiting)
			// The peer accepts exec but never sends exit status or channel close.
			conn.Wait()
		}
	})
	client, err := ConnectRamdiskSSH(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := client.Run(ctx, "/bin/sync"); done <- err }()
	select {
	case <-waiting:
	case <-time.After(3 * time.Second):
		t.Fatal("command was not accepted")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("command cancellation waited indefinitely for the peer")
	}
}

func TestRamdiskSSHAuthenticatesPinnedGuestAndStartsSFTP(t *testing.T) {
	o := ramdiskSSHFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, err := ConnectRamdiskSSH(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	sftp, err := client.OpenSFTP(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = sftp.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := client.Run(ctx, "/bin/echo", "a'b", "$(untrusted)")
	if err != nil {
		t.Fatal(err)
	}
	if string(output) != "'/bin/echo' 'a'\"'\"'b' '$(untrusted)'" {
		t.Fatal(string(output))
	}
}

func TestRamdiskSSHRejectsWrongHostAndCancelsOnlyCommand(t *testing.T) {
	t.Run("wrong key", func(t *testing.T) {
		o := ramdiskSSHFixture(t)
		_, key, _ := ed25519.GenerateKey(rand.Reader)
		signer, _ := ssh.NewSignerFromKey(key)
		o.HostKey = signer.PublicKey()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if client, err := ConnectRamdiskSSH(ctx, o); err == nil {
			client.Close()
			t.Fatal("unverified host accepted")
		}
	})
	t.Run("cancel command", func(t *testing.T) {
		client, err := ConnectRamdiskSSH(context.Background(), ramdiskSSHFixture(t))
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		if _, err := client.Run(ctx, "/wait"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		output, err := client.Run(context.Background(), "/bin/echo", "still connected")
		if err != nil || !strings.Contains(string(output), "still connected") {
			t.Fatal(err, string(output))
		}
	})
}
