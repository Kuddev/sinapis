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

func readRequest(t *testing.T, c net.Conn) (byte, byte, []byte) {
	t.Helper()
	var h [6]byte
	if _, err := io.ReadFull(c, h[:]); err != nil {
		t.Error(err)
		return 0, 0, nil
	}
	n := binary.LittleEndian.Uint32(h[:4])
	if n > maxPayload {
		t.Errorf("invalid request %d", n)
		return 0, 0, nil
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(c, payload); err != nil {
		t.Error(err)
	}
	return h[4], h[5], payload
}

func reply(t *testing.T, c net.Conn, code, ep byte, payload []byte) {
	t.Helper()
	h := make([]byte, 6+len(payload))
	binary.LittleEndian.PutUint32(h, uint32(len(payload)+2))
	h[4], h[5] = code, ep
	copy(h[6:], payload)
	if _, err := c.Write(h); err != nil {
		t.Error(err)
	}
}

func pipeClient(t *testing.T) (*VUSB, net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	v := NewVUSB(a)
	t.Cleanup(func() { v.Close(); b.Close() })
	return v, b
}

func TestVUSBControlWireAndNAKRetry(t *testing.T) {
	v, peer := pipeClient(t)
	setup := [8]byte{0x80, 6, 0, 1, 0, 0, 18, 0}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 2; i++ {
			ep, kind, payload := readRequest(t, peer)
			if ep != 0 || kind != msgData || !bytes.Equal(payload, setup[:]) {
				t.Errorf("request ep=%d kind=%d payload=%x", ep, kind, payload)
			}
			if i == 0 {
				reply(t, peer, codeNAK, 0, nil)
			} else {
				reply(t, peer, codeData, 0, []byte{18, 1, 0, 2})
			}
		}
	}()
	data, err := v.Control(context.Background(), setup, nil)
	if err != nil || !bytes.Equal(data, []byte{18, 1, 0, 2}) {
		t.Fatalf("control=%x %v", data, err)
	}
	<-done
}

func TestVUSBBulkRetainsRemainder(t *testing.T) {
	v, peer := pipeClient(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ep, kind, payload := readRequest(t, peer)
		if ep != 0x81 || kind != msgData || len(payload) != 0 {
			t.Error("invalid IN request")
		}
		reply(t, peer, codeData, ep, []byte("whole-packet"))
	}()
	first, err := v.Bulk(context.Background(), 0x81, nil, 5)
	if err != nil {
		t.Fatal(err)
	}
	second, err := v.Bulk(context.Background(), 0x81, nil, 20)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != "whole" || string(second) != "-packet" {
		t.Fatalf("remainder %q/%q", first, second)
	}
	<-done
}

func TestVUSBConcurrentEndpointsDemultiplex(t *testing.T) {
	v, peer := pipeClient(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a, _, _ := readRequest(t, peer)
		b, _, _ := readRequest(t, peer)
		reply(t, peer, codeData, b, []byte{b})
		reply(t, peer, codeData, a, []byte{a})
	}()
	var wait sync.WaitGroup
	for _, ep := range []byte{0x81, 0x82} {
		wait.Add(1)
		go func() {
			defer wait.Done()
			data, err := v.Bulk(context.Background(), ep, nil, 8)
			if err != nil || len(data) != 1 || data[0] != ep {
				t.Errorf("endpoint %x: %x %v", ep, data, err)
			}
		}()
	}
	wait.Wait()
	<-done
}

func TestVUSBCancelClosesUncorrelatedChannel(t *testing.T) {
	v, peer := pipeClient(t)
	go func() { readRequest(t, peer) }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := v.Control(ctx, [8]byte{0x80, 6, 0, 1, 0, 0, 18, 0}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancellation=%v", err)
	}
	if err := v.Reset(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled stream reused: %v", err)
	}
}

func TestVUSBResetAndDriverReset(t *testing.T) {
	v, peer := pipeClient(t)
	go func() {
		ep, kind, _ := readRequest(t, peer)
		if ep != 0 || kind != msgReset {
			t.Error("invalid reset")
		}
		reply(t, peer, codeReset, 0, nil)
		readRequest(t, peer)
		reply(t, peer, codeDriverReset, 0, nil)
	}()
	if err := v.Reset(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Control(context.Background(), [8]byte{0x80, 6, 0, 1, 0, 0, 18, 0}, nil); !errors.Is(err, ErrUSBReset) {
		t.Fatalf("driver reset=%v", err)
	}
}

func TestVUSBRejectsOversizedFrameAndTransfers(t *testing.T) {
	v, peer := pipeClient(t)
	if _, err := v.Bulk(context.Background(), 1, make([]byte, (32<<10)+1), 0); !errors.Is(err, ErrUSBProtocol) {
		t.Fatalf("oversized packet accepted: %v", err)
	}
	go func() {
		readRequest(t, peer)
		var h [4]byte
		binary.LittleEndian.PutUint32(h[:], maxVUSBFrame+1)
		peer.Write(h[:])
	}()
	if err := v.Reset(context.Background()); !errors.Is(err, ErrUSBProtocol) {
		t.Fatalf("oversized frame accepted: %v", err)
	}
}
