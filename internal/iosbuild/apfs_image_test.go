package iosbuild

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func apfsTestProcess(mode string) {
	files := map[string][]byte{}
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
	s, err := OpenAPFSImage(context.Background(), helper, image, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Abort)
	return s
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
