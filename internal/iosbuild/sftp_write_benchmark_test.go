package iosbuild

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// BenchmarkSFTPWriteLatency compares serial write vs continuous 32-in-flight
// sliding-window write under a 5 ms simulated per-packet RTT.
func BenchmarkSFTPWriteLatency(b *testing.B) {
	content := bytes.Repeat([]byte("benchmark-write-"), 128<<10) // 2 MiB
	for _, mode := range []string{"serial", "stream32"} {
		b.Run(mode, func(b *testing.B) {
			b.SetBytes(int64(len(content)))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				s, closePeer := benchmarkSFTPWriter(b, 5*time.Millisecond)
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				var err error
				if mode == "serial" {
					err = serialSFTPWrite(ctx, s, bytes.NewReader(content), int64(len(content)))
				} else {
					err = s.WriteFile(ctx, "/mnt1/benchmark", bytes.NewReader(content), int64(len(content)), 0644)
				}
				cancel()
				closePeer()
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func serialSFTPWrite(ctx context.Context, s *SFTP, src io.Reader, size int64) error {
	handle, err := s.open(ctx, "/mnt1/benchmark", 2|8|32)
	if err != nil {
		return err
	}
	defer s.closeHandle(ctx, handle)
	buf := make([]byte, sftpWriteChunk)
	var offset int64
	for offset < size {
		n, err := io.ReadFull(src, buf[:min(int64(len(buf)), size-offset)])
		if err != nil {
			return err
		}
		body := putString(put64(putString(nil, handle), uint64(offset)), buf[:n])
		if _, _, err := s.call(ctx, sftpWrite, body); err != nil {
			return err
		}
		offset += int64(n)
	}
	return s.setFileAttributes(ctx, "/mnt1/benchmark", put32(put32(nil, 4), 0644))
}

func benchmarkSFTPWriter(b *testing.B, delay time.Duration) (*SFTP, func()) {
	b.Helper()
	client, server := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		var writers sync.WaitGroup
		defer writers.Wait()
		var writeMu sync.Mutex
		send := func(kind byte, id uint32, body []byte) {
			packet := append(put32(nil, uint32(5+len(body))), kind)
			packet = append(put32(packet, id), body...)
			writeMu.Lock()
			defer writeMu.Unlock()
			_, _ = server.Write(packet)
		}
		okBody := putString(putString(put32(nil, sftpOK), nil), nil)
		for {
			var header [4]byte
			if _, err := io.ReadFull(server, header[:]); err != nil {
				return
			}
			packet := make([]byte, binary.BigEndian.Uint32(header[:]))
			if _, err := io.ReadFull(server, packet); err != nil || len(packet) < 5 {
				return
			}
			id := binary.BigEndian.Uint32(packet[1:5])
			switch packet[0] {
			case sftpInit:
				send(sftpVersion, 3, nil)
			case sftpOpen:
				send(sftpHandle, id, putString(nil, []byte("h")))
			case sftpClose, sftpSetstat:
				send(sftpStatus, id, okBody)
			case sftpWrite:
				writers.Add(1)
				go func() {
					defer writers.Done()
					time.Sleep(delay)
					send(sftpStatus, id, okBody)
				}()
			default:
				return
			}
		}
	}()
	s, err := NewSFTP(context.Background(), client)
	if err != nil {
		client.Close()
		server.Close()
		<-done
		b.Fatal(err)
	}
	return s, func() { client.Close(); server.Close(); <-done }
}
