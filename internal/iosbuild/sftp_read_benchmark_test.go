package iosbuild

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// A 5 ms delayed reply models round-trip waiting, not iOS or USB throughput.
// The serial case retains the previous one-request-at-a-time read strategy.
func BenchmarkSFTPReadLatency(b *testing.B) {
	content := bytes.Repeat([]byte("benchmark-data--"), 128<<10)
	for _, mode := range []string{"serial", "window16"} {
		b.Run(mode, func(b *testing.B) {
			b.SetBytes(int64(len(content)))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				s, closePeer := benchmarkSFTPReader(b, content, 5*time.Millisecond)
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				var n int64
				var err error
				if mode == "serial" {
					n, err = serialSFTPRead(ctx, s, int64(len(content)))
				} else {
					n, err = s.ReadFile(ctx, "/mnt1/benchmark", io.Discard, int64(len(content)))
				}
				cancel()
				closePeer()
				if err != nil || n != int64(len(content)) {
					b.Fatal(n, err)
				}
			}
		})
	}
}

func serialSFTPRead(ctx context.Context, s *SFTP, limit int64) (int64, error) {
	handle, err := s.open(ctx, "/mnt1/benchmark", 1)
	if err != nil {
		return 0, err
	}
	defer s.closeHandle(ctx, handle)
	var total int64
	for {
		kind, body, err := s.call(ctx, sftpRead, put32(put64(putString(nil, handle), uint64(total)), uint32(min(32768, limit-total+1))))
		var status *SFTPError
		if errors.As(err, &status) && status.Code == sftpEOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
		p := packetReader{data: body}
		data := p.bytes()
		if kind != sftpData || p.err != nil || len(data) == 0 || int64(len(data)) > limit-total {
			return total, errors.New("invalid serial read")
		}
		total += int64(len(data))
	}
}

func benchmarkSFTPReader(b *testing.B, content []byte, delay time.Duration) (*SFTP, func()) {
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
			case sftpClose:
				send(sftpStatus, id, putString(putString(put32(nil, sftpOK), nil), nil))
			case sftpRead:
				p := packetReader{data: packet[5:]}
				_ = p.bytes()
				offset, size := p.u64(), p.u32()
				writers.Add(1)
				go func() {
					defer writers.Done()
					time.Sleep(delay)
					if offset >= uint64(len(content)) {
						send(sftpStatus, id, putString(putString(put32(nil, sftpEOF), nil), nil))
					} else {
						send(sftpData, id, putString(nil, content[offset:min(offset+uint64(size), uint64(len(content)))]))
					}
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
