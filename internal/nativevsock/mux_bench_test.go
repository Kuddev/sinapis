package nativevsock

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"slices"
	"testing"
	"time"
)

// echoGuest uses the same wire peer for both mux revisions. Its reply also
// acknowledges the echoed bytes, as a guest that has consumed them would.
func echoGuest(conn net.Conn, acknowledgeEvery uint32) error {
	var frame [headerSize + maxPayload]byte
	h := frame[:headerSize]
	var forwarded uint32
	for {
		if _, err := io.ReadFull(conn, h); err != nil {
			return err
		}
		size := binary.LittleEndian.Uint32(h[24:])
		if size > maxPayload {
			return io.ErrUnexpectedEOF
		}
		if _, err := io.ReadFull(conn, frame[headerSize:headerSize+size]); err != nil {
			return err
		}
		op := binary.LittleEndian.Uint16(h[30:])
		switch op {
		case request:
			op = response
		case data:
			forwarded += size
			if acknowledgeEvery != 0 {
				// Simulate a draining upload peer. Return credit after half
				// a window, and one receipt byte per complete upload.
				if forwarded%acknowledgeEvery == 0 {
					size = 1
				} else if forwarded%(windowSize/2) == 0 {
					op, size = creditUpdate, 0
				} else {
					continue
				}
				binary.LittleEndian.PutUint32(h[24:], size)
			}
		case creditRequest:
			op = creditUpdate
		default:
			continue
		}
		binary.LittleEndian.PutUint64(h, 3)
		binary.LittleEndian.PutUint64(h[8:], 2)
		local := binary.LittleEndian.Uint32(h[16:])
		copy(h[16:20], h[20:24])
		binary.LittleEndian.PutUint32(h[20:], local)
		binary.LittleEndian.PutUint16(h[30:], op)
		binary.LittleEndian.PutUint32(h[36:], 1<<20)
		binary.LittleEndian.PutUint32(h[40:], forwarded)
		if err := writeAll(conn, frame[:headerSize+size]); err != nil {
			return err
		}
	}
}

func BenchmarkMux(b *testing.B) {
	for _, tc := range []struct {
		name   string
		size   int
		upload bool
	}{{"RPC64", 64, false}, {"Bulk64KiB", 64 << 10, false}, {"Upload8MiB", 8 << 20, true}} {
		b.Run(tc.name, func(b *testing.B) {
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				b.Fatal(err)
			}
			defer listener.Close()
			host, err := net.Dial("tcp4", listener.Addr().String())
			if err != nil {
				b.Fatal(err)
			}
			defer host.Close()
			peer, err := listener.Accept()
			if err != nil {
				b.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer peer.Close()
				var interval uint32
				if tc.upload {
					interval = uint32(tc.size)
				}
				_ = echoGuest(peer, interval)
			}()
			defer func() { peer.Close(); <-done }()
			mux, err := New(host, 3)
			if err != nil {
				b.Fatal(err)
			}
			defer mux.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			stream, err := mux.DialContext(ctx, 1339)
			if err != nil {
				b.Fatal(err)
			}
			defer stream.Close()
			stream.SetDeadline(time.Now().Add(time.Minute))
			buf := make([]byte, tc.size)
			var samples [8192]time.Duration
			var n int
			b.SetBytes(int64(tc.size))
			b.ReportAllocs()
			for b.Loop() {
				start := time.Now()
				reply := buf
				if tc.upload {
					if n, err := io.Copy(stream, io.LimitReader(bytes.NewReader(buf), int64(tc.size))); err != nil || n != int64(tc.size) {
						b.Fatal(n, err)
					}
					reply = buf[:1]
				} else if _, err := stream.Write(buf); err != nil {
					b.Fatal(err)
				}
				if _, err := io.ReadFull(stream, reply); err != nil {
					b.Fatal(err)
				}
				samples[n%len(samples)] = time.Since(start)
				n++
			}
			latencies := samples[:min(n, len(samples))]
			slices.Sort(latencies)
			b.ReportMetric(float64(latencies[(99*len(latencies)+99)/100-1])/1000, "p99-us")
		})
	}
}

// net/http passes a limited reader to the guest connection for known-size
// request bodies. Measure its copy and frame count before chardev I/O.
func BenchmarkUploadWindow(b *testing.B) {
	m := &Mux{streams: make(map[uint32]*Conn), out: make(chan packet, 64)}
	c := &Conn{mux: m, local: 1025, remote: 1339, connected: true, peerAllocation: windowSize}
	m.streams[c.local] = c
	data := make([]byte, windowSize)
	b.SetBytes(windowSize)
	b.ReportAllocs()
	var frames int
	for b.Loop() {
		n, err := io.Copy(c, io.LimitReader(bytes.NewReader(data), windowSize))
		if err != nil || n != windowSize {
			b.Fatal(n, err)
		}
		for len(m.out) > 0 {
			p := <-m.out
			c.peerForwarded += uint32(len(p.payload))
			p.releaseOutput()
			frames++
		}
		if c.peerForwarded != c.sent {
			b.Fatal("incomplete window")
		}
	}
	b.ReportMetric(float64(frames)/float64(b.N), "frames/MiB")
}
