package iosbuild

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
)

func readSFTP(t *testing.T, c net.Conn) (byte, uint32, []byte) {
	t.Helper()
	var h [4]byte
	if _, err := io.ReadFull(c, h[:]); err != nil {
		t.Error(err)
		return 0, 0, nil
	}
	n := binary.BigEndian.Uint32(h[:])
	if n < 5 || n > maxSFTPPacket {
		t.Error("invalid client packet")
		return 0, 0, nil
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(c, data); err != nil {
		t.Error(err)
	}
	return data[0], binary.BigEndian.Uint32(data[1:5]), data[5:]
}
func sendSFTP(t *testing.T, c net.Conn, kind byte, id uint32, payload []byte) {
	t.Helper()
	data := put32(nil, uint32(5+len(payload)))
	data = append(data, kind)
	data = put32(data, id)
	data = append(data, payload...)
	if _, err := c.Write(data); err != nil {
		t.Error(err)
	}
}
func sendStatus(t *testing.T, c net.Conn, id, code uint32) {
	sendSFTP(t, c, sftpStatus, id, putString(putString(put32(nil, code), nil), nil))
}
func sftpFixture(t *testing.T, serve func(net.Conn)) *SFTP {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	go func() {
		kind, version, _ := readSFTP(t, b)
		if kind != sftpInit || version != 3 {
			t.Error("invalid SFTP handshake")
		}
		sendSFTP(t, b, sftpVersion, 3, nil)
		serve(b)
	}()
	s, err := NewSFTP(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSFTPReadFileAndRemoteAttributes(t *testing.T) {
	content := []byte("guest driver bytes")
	s := sftpFixture(t, func(c net.Conn) {
		kind, id, body := readSFTP(t, c)
		if kind != sftpLstat {
			t.Error("expected LSTAT")
		}
		p := packetReader{data: body}
		if p.text() != "/mnt1/driver" {
			t.Error("wrong guest path")
		}
		sendSFTP(t, c, sftpAttrs, id, put32(put64(put32(nil, 1|4), uint64(len(content))), 0100644))
		kind, id, _ = readSFTP(t, c)
		if kind != sftpOpen {
			t.Error("expected OPEN")
		}
		sendSFTP(t, c, sftpHandle, id, putString(nil, []byte("h")))
		kind, id, _ = readSFTP(t, c)
		if kind != sftpRead {
			t.Error("expected READ")
		}
		sendSFTP(t, c, sftpData, id, putString(nil, content))
		_, id, _ = readSFTP(t, c)
		sendStatus(t, c, id, sftpEOF)
		kind, id, _ = readSFTP(t, c)
		if kind != sftpClose {
			t.Error("expected CLOSE")
		}
		sendStatus(t, c, id, sftpOK)
	})
	stat, err := s.Stat(context.Background(), "/mnt1/driver")
	if err != nil || stat.Size != uint64(len(content)) || stat.Mode != 0100644 {
		t.Fatalf("stat=%+v %v", stat, err)
	}
	var output bytes.Buffer
	n, err := s.ReadFile(context.Background(), "/mnt1/driver", &output, 100)
	if err != nil || n != int64(len(content)) || !bytes.Equal(content, output.Bytes()) {
		t.Fatalf("read=%q %d %v", output.String(), n, err)
	}
}

func TestSFTPReadlinkPreservesGuestAlias(t *testing.T) {
	s := sftpFixture(t, func(c net.Conn) {
		kind, id, body := readSFTP(t, c)
		reader := packetReader{data: body}
		if kind != sftpReadlink || reader.text() != "/mnt1/vh" {
			t.Error("incorrect readlink request")
		}
		payload := put32(nil, 1)
		payload = putString(payload, []byte("/usr/lib/launchdhook-vphone.dylib"))
		payload = putString(payload, nil)
		payload = put32(payload, 0)
		sendSFTP(t, c, sftpName, id, payload)
	})
	target, err := s.Readlink(context.Background(), "/mnt1/vh")
	if err != nil || target != "/usr/lib/launchdhook-vphone.dylib" {
		t.Fatal(target, err)
	}
}

func TestSFTPWriteUsesExclusiveCreateAndExactPayload(t *testing.T) {
	// Cross a full window and end with a one-byte packet.
	size := (sftpWriteWindow+1)*sftpWriteChunk + 1
	content := strings.Repeat("payload", size/7+1)[:size]
	handle := []byte("file\x00handle")
	var received bytes.Buffer
	s := sftpFixture(t, func(c net.Conn) {
		kind, id, body := readSFTP(t, c)
		p := packetReader{data: body}
		name := p.text()
		flags := p.u32()
		if kind != sftpOpen || name != "/mnt1/file.new" || flags != 2|8|32 {
			t.Error("write must exclusively create temporary path")
		}
		sendSFTP(t, c, sftpHandle, id, putString(nil, handle))
		for received.Len() < len(content) {
			var pending []uint32
			for len(pending) < sftpWriteWindow && received.Len() < len(content) {
				kind, id, body = readSFTP(t, c)
				p = packetReader{data: body}
				gotHandle := p.bytes()
				offset := p.u64()
				data := p.bytes()
				if kind != sftpWrite || !bytes.Equal(gotHandle, handle) || p.err != nil || len(p.data) != 0 ||
					offset != uint64(received.Len()) || len(data) != min(sftpWriteChunk, size-received.Len()) {
					t.Error("invalid write offset or packet size")
					c.Close()
					return
				}
				received.Write(data)
				pending = append(pending, id)
			}
			// 收齐一批再逆序确认，证明既没有逐块等待，也不依赖回复顺序。
			for i := len(pending) - 1; i >= 0; i-- {
				sendStatus(t, c, pending[i], sftpOK)
			}
		}
		kind, id, _ = readSFTP(t, c)
		if kind != sftpSetstat {
			t.Error("expected permissions")
		}
		sendStatus(t, c, id, sftpOK)
		kind, id, _ = readSFTP(t, c)
		if kind != sftpClose {
			t.Error("expected CLOSE")
		}
		sendStatus(t, c, id, sftpOK)
	})
	if err := s.WriteFile(context.Background(), "/mnt1/file.new", strings.NewReader(content), int64(len(content)), 0755); err != nil {
		t.Fatal(err)
	}
	if received.String() != content {
		t.Fatal("file data changed")
	}
}

func TestSFTPWriteBatchRejectsFailedAndDuplicateReplies(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		t.Run(map[bool]string{false: "guest error", true: "duplicate ID"}[duplicate], func(t *testing.T) {
			s := sftpFixture(t, func(c net.Conn) {
				_, first, _ := readSFTP(t, c)
				_, second, _ := readSFTP(t, c)
				sendStatus(t, c, first, sftpOK)
				if duplicate {
					sendStatus(t, c, first, sftpOK)
				} else {
					sendStatus(t, c, second, 3)
				}
			})
			if err := s.writeStream(context.Background(), []byte("h"), bytes.NewReader(make([]byte, sftpWriteChunk+16)), sftpWriteChunk+16); err == nil {
				t.Fatal("invalid batch was accepted")
			}
		})
	}
}

func TestSFTPRejectsMismatchedResponseAndLimit(t *testing.T) {
	t.Run("response ID", func(t *testing.T) {
		s := sftpFixture(t, func(c net.Conn) { _, id, _ := readSFTP(t, c); sendSFTP(t, c, sftpAttrs, id+1, put32(nil, 0)) })
		if _, err := s.Stat(context.Background(), "/mnt1/file"); err == nil {
			t.Fatal("mismatched ID accepted")
		}
	})
	t.Run("read limit", func(t *testing.T) {
		s := sftpFixture(t, func(c net.Conn) {
			_, id, _ := readSFTP(t, c)
			sendSFTP(t, c, sftpHandle, id, putString(nil, []byte("h")))
			_, id, _ = readSFTP(t, c)
			sendSFTP(t, c, sftpData, id, putString(nil, []byte("abc")))
			_, id, _ = readSFTP(t, c)
			sendStatus(t, c, id, sftpOK)
		})
		var out bytes.Buffer
		if _, err := s.ReadFile(context.Background(), "/mnt1/file", &out, 2); err == nil {
			t.Fatal("read limit ignored")
		}
	})
	t.Run("guest error", func(t *testing.T) {
		s := sftpFixture(t, func(c net.Conn) { _, id, _ := readSFTP(t, c); sendStatus(t, c, id, 3) })
		_, err := s.Stat(context.Background(), "/mnt1/file")
		var status *SFTPError
		if !errors.As(err, &status) || status.Code != 3 {
			t.Fatalf("guest error=%v", err)
		}
	})
}

func TestSFTPReadDir(t *testing.T) {
	s := sftpFixture(t, func(c net.Conn) {
		_, id, _ := readSFTP(t, c)
		sendSFTP(t, c, sftpHandle, id, putString(nil, []byte("d")))
		_, id, _ = readSFTP(t, c)
		payload := put32(nil, 1)
		payload = putString(payload, []byte("driver"))
		payload = putString(payload, []byte("ignored long name"))
		payload = put32(put64(put32(payload, 1|4), 12), 0100644)
		sendSFTP(t, c, sftpName, id, payload)
		_, id, _ = readSFTP(t, c)
		sendStatus(t, c, id, sftpEOF)
		_, id, _ = readSFTP(t, c)
		sendStatus(t, c, id, sftpOK)
	})
	entries, err := s.ReadDir(context.Background(), "/mnt1")
	if err != nil || len(entries) != 1 || entries[0].Name != "driver" {
		t.Fatalf("directory=%+v %v", entries, err)
	}
}

func TestSFTPAttributesCarryOwnerGroupAndMode(t *testing.T) {
	for _, status := range []uint32{sftpOK, 3} {
		s := sftpFixture(t, func(c net.Conn) {
			kind, id, body := readSFTP(t, c)
			p := packetReader{data: body}
			if kind != sftpSetstat || p.text() != "/mnt1/file.partial" || p.u32() != 2 || p.u32() != 0 || p.u32() != 0 || p.err != nil || len(p.data) != 0 {
				t.Error("incorrect metadata request")
			}
			sendStatus(t, c, id, status)
			if status == sftpOK {
				kind, id, body = readSFTP(t, c)
				p = packetReader{data: body}
				if kind != sftpSetstat || p.text() != "/mnt1/file.partial" || p.u32() != 4 || p.u32() != 04755 || p.err != nil || len(p.data) != 0 {
					t.Error("permissions must follow ownership, including set-ID bits")
				}
				sendStatus(t, c, id, sftpOK)
			}
		})
		err := s.SetAttributes(context.Background(), "/mnt1/file.partial", 0, 0, 04755)
		if status == sftpOK && err != nil {
			t.Fatal(err)
		}
		if status != sftpOK {
			var reply *SFTPError
			if !errors.As(err, &reply) || reply.Code != status {
				t.Fatal("metadata failure was lost", err)
			}
		}
	}
}

func TestSFTPWritePropagatesCloseFailure(t *testing.T) {
	s := sftpFixture(t, func(c net.Conn) {
		_, id, _ := readSFTP(t, c)
		sendSFTP(t, c, sftpHandle, id, putString(nil, []byte("h")))
		kind, id, _ := readSFTP(t, c)
		if kind != sftpSetstat {
			t.Error("expected empty file permissions")
		}
		sendStatus(t, c, id, sftpOK)
		kind, id, _ = readSFTP(t, c)
		if kind != sftpClose {
			t.Error("expected file close")
		}
		sendStatus(t, c, id, 4)
	})
	err := s.WriteFile(context.Background(), "/mnt1/empty.partial", strings.NewReader(""), 0, 0644)
	var status *SFTPError
	if !errors.As(err, &status) || status.Code != 4 {
		t.Fatal("write close failure was discarded", err)
	}
}
