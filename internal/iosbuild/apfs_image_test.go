package iosbuild

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func apfsTestProcess(mode string) {
	files := map[string][]byte{}
	if mode == "volume" {
		files["/empty"] = nil
		files["/large"] = bytes.Repeat([]byte("cache"), 120000)
	}
	for {
		var h [20]byte
		if _, err := io.ReadFull(os.Stdin, h[:]); err != nil {
			return
		}
		op, length := binary.LittleEndian.Uint32(h[:]), binary.LittleEndian.Uint32(h[4:])
		size := binary.LittleEndian.Uint64(h[12:])
		if length > 4096 || size > 1<<20 {
			os.Exit(81)
		}
		name := make([]byte, length)
		if _, err := io.ReadFull(os.Stdin, name); err != nil {
			return
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(os.Stdin, payload); err != nil {
			return
		}
		if string(name) != "/" && mode == "hold" {
			time.Sleep(30 * time.Second)
			return
		}
		var output []byte
		var status int32
		switch op {
		case 1:
			output = make([]byte, 24)
			binary.LittleEndian.PutUint32(output, 0040755)
			if mode == "short-stat" && string(name) != "/" {
				output = output[:8]
			}
		case 2:
			var ok bool
			output, ok = files[string(name)]
			if !ok {
				status = -2
			}
		case 3:
			files[string(name)] = payload
		case 4, 5, 6, 7:
		case 10:
			switch string(name) {
			case "/":
				output = []byte("z\x00a\x00")
			case "/old":
				status = -38
			case "/missing":
				status = -2
			}
		default:
			status = -38
		}
		var r [12]byte
		binary.LittleEndian.PutUint32(r[:], uint32(status))
		binary.LittleEndian.PutUint64(r[4:], uint64(len(output)))
		if mode == "oversized" && string(name) != "/" {
			binary.LittleEndian.PutUint64(r[4:], 9<<30)
		}
		if mode == "truncated" && string(name) != "/" {
			os.Stdout.Write(r[:3])
			return
		}
		os.Stdout.Write(r[:])
		os.Stdout.Write(output)
		if (mode == "oversized" || mode == "short-stat") && string(name) != "/" {
			// Exit successfully even after an invalid reply: Close must keep
			// the protocol failure instead of approving the modified image.
			return
		}
	}
}

func openAPFSTest(t *testing.T, mode string) *APFSImage {
	t.Helper()
	t.Setenv("SINAPIS_APFS_TEST_MODE", mode)
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(t.TempDir(), "prepared image 芥子.apfs")
	if err = os.WriteFile(image, []byte("synthetic image transport fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenAPFSImage(context.Background(), helper, image, mode != "volume")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Abort)
	return s
}

func TestAPFSStreamRequiresExactConsumption(t *testing.T) {
	for _, mode := range []string{"too-small", "too-large", "unread", "failed"} {
		t.Run(mode, func(t *testing.T) {
			img := openAPFSTest(t, "volume")
			size := int64(600000)
			if mode == "too-small" {
				size--
			}
			if mode == "too-large" {
				size++
			}
			called := false
			err := img.streamFile(t.Context(), "/large", size, func(r io.Reader) error {
				called = true
				if mode == "failed" {
					return io.ErrClosedPipe
				}
				return nil
			})
			if err == nil || called != (size == 600000) || mode == "failed" && !errors.Is(err, io.ErrClosedPipe) {
				t.Fatal(called, err)
			}
			if _, err := img.Stat(t.Context(), "/"); err == nil {
				t.Fatal("reused interrupted response")
			}
			if img.Close() == nil {
				t.Fatal("unconsumed response accepted")
			}
		})
	}
}

func TestAPFSReadDir(t *testing.T) {
	s := openAPFSTest(t, "files")
	ctx := context.Background()
	if _, err := s.ReadDir(ctx, "/missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	got, err := s.ReadDir(ctx, "/")
	if err != nil || len(got) != 2 || got[0].Name != "a" || got[1].Name != "z" || got[1].Mode != 0040755 {
		t.Fatal(got, err)
	}
	if empty, err := s.ReadDir(ctx, "/a"); err != nil || len(empty) != 0 {
		t.Fatal(empty, err)
	}
	if _, err := s.ReadDir(ctx, "/old"); err == nil || !strings.Contains(err.Error(), "update sinapis-apfs") {
		t.Fatal(err)
	}
	if err := s.Close(); err == nil {
		t.Fatal("old helper was accepted")
	}
}

func TestAPFSDirNamesRejectInvalidRecords(t *testing.T) {
	for _, data := range []string{"a", "b\x00c", "\x00", ".\x00", "..\x00", "../x\x00", "a/b\x00",
		"a\\b\x00", "a\n\x00", "\xff\x00", "a\x00b\x00a\x00", strings.Repeat("z\x00", 16385)} {
		if _, err := apfsDirNames(data); err == nil {
			t.Fatalf("accepted invalid listing (%d bytes)", len(data))
		}
	}
}

func TestAPFSImageStreamsFilesAndRejectsInvalidPaths(t *testing.T) {
	s := openAPFSTest(t, "files")
	ctx := context.Background()
	data := bytes.Repeat([]byte("ramdisk file\x00"), 20000)
	if err := s.WriteFile(ctx, "/usr/local/bin/agent", bytes.NewReader(data), int64(len(data)), 0755); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteFile(ctx, "/invalid", nil, 1, 0755); err == nil {
		t.Fatal("missing content accepted")
	}
	var got bytes.Buffer
	if n, err := s.ReadFile(ctx, "/usr/local/bin/agent", &got, int64(len(data))); err != nil || n != int64(len(data)) || !bytes.Equal(got.Bytes(), data) {
		t.Fatal(n, err)
	}
	if _, err := s.ReadFile(ctx, "/missing", &got, 100); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, name := range []string{"relative", "/../outside", "/a/../../file", "/a\x00b", "/a\\b"} {
		if err := s.Mkdir(ctx, name, 0755); err == nil {
			t.Fatal("invalid image path accepted", name)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAPFSImageBoundsResponsesAndCancelsBlockedRequests(t *testing.T) {
	for _, mode := range []string{"oversized", "truncated", "hold"} {
		t.Run(mode, func(t *testing.T) {
			s := openAPFSTest(t, mode)
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			start := time.Now()
			var got bytes.Buffer
			if _, err := s.ReadFile(ctx, "/file", &got, 10); err == nil {
				t.Fatal("invalid helper reply accepted")
			} else if mode == "hold" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("cancellation cause was lost", err)
			}
			if time.Since(start) > 3*time.Second {
				t.Fatal("image helper failed to stop")
			}
			if got.Len() != 0 {
				t.Fatal("invalid response was consumed")
			}
			if err := s.Close(); err == nil || s.Close() != err {
				t.Fatal("failed image was accepted by Close", err)
			}
		})
	}
}

func TestAPFSImageKeepsInvalidStatAndShortWriteFailures(t *testing.T) {
	t.Run("stat", func(t *testing.T) {
		s := openAPFSTest(t, "short-stat")
		if _, err := s.Stat(context.Background(), "/file"); err == nil {
			t.Fatal("short metadata accepted")
		}
		if err := s.Close(); err == nil {
			t.Fatal("invalid metadata allowed publication")
		}
	})
	t.Run("write", func(t *testing.T) {
		s := openAPFSTest(t, "files")
		ctx := context.Background()
		if err := s.WriteFile(ctx, "/file", bytes.NewReader([]byte("short")), 100, 0600); err == nil {
			t.Fatal("short file accepted")
		}
		if _, err := s.Stat(ctx, "/"); err == nil {
			t.Fatal("incomplete request stream reused")
		}
		if err := s.Close(); err == nil {
			t.Fatal("partial file allowed publication")
		}
	})
}

func TestAPFSImageWithVolumePassesPartAndVolAndSyncs(t *testing.T) {
	t.Setenv("SINAPIS_APFS_TEST_MODE", "files")
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(t.TempDir(), "Disk.img")
	if err = os.WriteFile(image, []byte("synthetic gpt image"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenAPFSImageWithVolume(context.Background(), helper, image, true, 2, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Abort()
	wantArgs := []string{helper, "session", image, "write", "part=2", "vol=5"}
	if len(s.cmd.Args) != len(wantArgs) {
		t.Fatalf("args=%v want %v", s.cmd.Args, wantArgs)
	}
	for i := range wantArgs {
		if s.cmd.Args[i] != wantArgs[i] {
			t.Fatalf("arg[%d]=%q want %q", i, s.cmd.Args[i], wantArgs[i])
		}
	}
	if err := s.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}
