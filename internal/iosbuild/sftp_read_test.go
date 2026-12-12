package iosbuild

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestSFTPReadPipelinesAndReordersData(t *testing.T) {
	content := make([]byte, 2*sftpReadWindow*sftpReadChunk)
	for i := range content {
		content[i] = byte(i/sftpReadChunk + i%251)
	}
	s := sftpFixture(t, func(c net.Conn) {
		_, id, _ := readSFTP(t, c)
		sendSFTP(t, c, sftpHandle, id, putString(nil, []byte("read-handle")))
		for base := 0; base < len(content); base += sftpReadWindow * sftpReadChunk {
			var ids [sftpReadWindow]uint32
			for i := range ids {
				kind, id, body := readSFTP(t, c)
				p := packetReader{data: body}
				if kind != sftpRead || p.text() != "read-handle" || p.u64() != uint64(base+i*sftpReadChunk) ||
					p.u32() != sftpReadChunk || p.err != nil || len(p.data) != 0 {
					t.Error("invalid read request", base, i)
					c.Close()
					return
				}
				ids[i] = id
			}
			for i := len(ids) - 1; i >= 0; i-- {
				start := base + i*sftpReadChunk
				sendSFTP(t, c, sftpData, ids[i], putString(nil, content[start:start+sftpReadChunk]))
			}
		}
		_, id, body := readSFTP(t, c)
		p := packetReader{data: body}
		_ = p.text()
		if p.u64() != uint64(len(content)) || p.u32() != 1 {
			t.Error("missing read limit probe")
		}
		sendStatus(t, c, id, sftpEOF)
		_, id, _ = readSFTP(t, c)
		sendStatus(t, c, id, sftpOK)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var out bytes.Buffer
	n, err := s.ReadFile(ctx, "/mnt1/large", &out, int64(len(content)))
	if err != nil || n != int64(len(content)) || !bytes.Equal(content, out.Bytes()) {
		t.Fatalf("pipelined read bytes=%d, error=%v, correct=%v", n, err, bytes.Equal(content, out.Bytes()))
	}
}

func TestSFTPReadFillsShortResponsesAndDrainsEOF(t *testing.T) {
	content := make([]byte, 40000)
	for i := range content {
		content[i] = byte(i % 251)
	}
	s := sftpFixture(t, func(c net.Conn) {
		_, id, _ := readSFTP(t, c)
		sendSFTP(t, c, sftpHandle, id, putString(nil, []byte("h")))
		_, first, _ := readSFTP(t, c)
		_, second, _ := readSFTP(t, c)
		_, eof, _ := readSFTP(t, c)
		sendSFTP(t, c, sftpData, second, putString(nil, content[32768:]))
		sendStatus(t, c, eof, sftpEOF)
		sendSFTP(t, c, sftpData, first, putString(nil, content[:100]))
		_, id, body := readSFTP(t, c)
		p := packetReader{data: body}
		_ = p.text()
		if p.u64() != 100 || p.u32() != 32668 {
			t.Error("short read was not filled")
		}
		sendSFTP(t, c, sftpData, id, putString(nil, content[100:24000]))
		_, id, body = readSFTP(t, c)
		p = packetReader{data: body}
		_ = p.text()
		if p.u64() != 24000 || p.u32() != 8768 {
			t.Error("second short read was not filled")
		}
		sendSFTP(t, c, sftpData, id, putString(nil, content[24000:32768]))
		_, id, body = readSFTP(t, c)
		p = packetReader{data: body}
		_ = p.text()
		if p.u64() != 40000 {
			t.Error("EOF was not checked at actual end")
		}
		sendStatus(t, c, id, sftpEOF)
		_, id, _ = readSFTP(t, c)
		sendStatus(t, c, id, sftpOK)
		// The next operation must consume its own response after all queued EOFs.
		_, id, _ = readSFTP(t, c)
		sendSFTP(t, c, sftpAttrs, id, put32(put64(put32(nil, 1|4), uint64(len(content))), 0100644))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var out bytes.Buffer
	n, err := s.ReadFile(ctx, "/mnt1/short", &out, 65536)
	if err != nil || n != int64(len(content)) || !bytes.Equal(content, out.Bytes()) {
		t.Fatal(n, err)
	}
	if info, err := s.Stat(ctx, "/mnt1/short"); err != nil || info.Size != uint64(len(content)) {
		t.Fatal(info, err)
	}
}

func TestSFTPReadRejectsBrokenWindow(t *testing.T) {
	for _, mode := range []string{"duplicate", "unknown", "oversize", "trailing", "empty", "guest-error", "data-after-eof", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			a, b := net.Pipe()
			t.Cleanup(func() { a.Close(); b.Close() })
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				kind, _, _ := readSFTP(t, b)
				if kind != sftpInit {
					t.Error("missing init")
					return
				}
				sendSFTP(t, b, sftpVersion, 3, nil)
				_, id, _ := readSFTP(t, b)
				sendSFTP(t, b, sftpHandle, id, putString(nil, []byte("h")))
				_, first, _ := readSFTP(t, b)
				_, second, _ := readSFTP(t, b)
				switch mode {
				case "duplicate":
					sendStatus(t, b, first, sftpEOF)
					sendStatus(t, b, first, sftpEOF)
				case "unknown":
					sendStatus(t, b, second+50, sftpEOF)
				case "oversize":
					sendSFTP(t, b, sftpData, first, putString(nil, make([]byte, 32769)))
				case "trailing":
					sendSFTP(t, b, sftpData, first, append(putString(nil, []byte("a")), 0))
				case "empty":
					sendSFTP(t, b, sftpData, first, putString(nil, nil))
				case "guest-error":
					sendStatus(t, b, first, 3)
				case "data-after-eof":
					sendStatus(t, b, first, sftpEOF)
					sendSFTP(t, b, sftpData, second, putString(nil, []byte("late")))
				case "cancel":
					cancel()
				}
				// Failed reads discard the channel, including undelivered replies.
				var one [1]byte
				if _, err := b.Read(one[:]); err == nil {
					t.Error("failed read left channel open")
				}
			}()
			s, err := NewSFTP(ctx, a)
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.ReadFile(ctx, "/mnt1/data", io.Discard, 65535)
			if err == nil {
				t.Fatal("invalid reply accepted")
			}
			if mode == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal("cancellation lost", err)
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("reader did not release server")
			}
		})
	}
}

func TestSFTPReadPropagatesCloseFailure(t *testing.T) {
	s := sftpFixture(t, func(c net.Conn) {
		_, id, _ := readSFTP(t, c)
		sendSFTP(t, c, sftpHandle, id, putString(nil, []byte("h")))
		_, id, _ = readSFTP(t, c)
		sendStatus(t, c, id, sftpEOF)
		_, id, _ = readSFTP(t, c)
		sendStatus(t, c, id, 4)
	})
	_, err := s.ReadFile(context.Background(), "/mnt1/empty", io.Discard, 0)
	var status *SFTPError
	if !errors.As(err, &status) || status.Code != 4 {
		t.Fatal("close failure was discarded", err)
	}
}

type failedSFTPWriter struct{ err error }

func (w failedSFTPWriter) Write(p []byte) (int, error) { return len(p) / 2, w.err }

func TestSFTPReadWriterFailureKeepsLaterCallsAligned(t *testing.T) {
	for _, failure := range []error{nil, errors.New("disk full")} {
		s := sftpFixture(t, func(c net.Conn) {
			_, id, _ := readSFTP(t, c)
			sendSFTP(t, c, sftpHandle, id, putString(nil, []byte("h")))
			_, first, _ := readSFTP(t, c)
			_, second, _ := readSFTP(t, c)
			sendSFTP(t, c, sftpData, second, putString(nil, make([]byte, 32768)))
			sendSFTP(t, c, sftpData, first, putString(nil, make([]byte, 32768)))
			kind, id, _ := readSFTP(t, c)
			if kind != sftpClose {
				t.Error("missing close after writer failure")
			}
			sendStatus(t, c, id, sftpOK)
			_, id, _ = readSFTP(t, c)
			sendSFTP(t, c, sftpAttrs, id, put32(put64(put32(nil, 1|4), 65536), 0100644))
		})
		n, err := s.ReadFile(context.Background(), "/mnt1/data", failedSFTPWriter{failure}, 65535)
		want := failure
		if want == nil {
			want = io.ErrShortWrite
		}
		if n != 16384 || !errors.Is(err, want) {
			t.Fatal(n, err)
		}
		if _, err := s.Stat(context.Background(), "/mnt1/data"); err != nil {
			t.Fatal(err)
		}
	}
}
