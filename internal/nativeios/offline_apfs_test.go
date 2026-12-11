package nativeios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/iosbuild"
	"howett.net/plist"
)

type memAPFSVolume struct {
	mu       sync.Mutex
	files    map[string][]byte
	dirs     map[string]bool
	symlinks map[string]string
	synced   bool
	closed   bool
}

func newMemAPFSVolume() *memAPFSVolume {
	return &memAPFSVolume{
		files:    map[string][]byte{},
		dirs:     map[string]bool{"/": true},
		symlinks: map[string]string{},
	}
}

func (m *memAPFSVolume) Stat(_ context.Context, name string) (iosbuild.RemoteFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.symlinks[name]; ok {
		return iosbuild.RemoteFile{Name: filepath.Base(name), Mode: 0o120777}, nil
	}
	if m.dirs[name] {
		return iosbuild.RemoteFile{Name: filepath.Base(name), Mode: 0o040755}, nil
	}
	if data, ok := m.files[name]; ok {
		return iosbuild.RemoteFile{Name: filepath.Base(name), Mode: 0o100644, Size: uint64(len(data))}, nil
	}
	return iosbuild.RemoteFile{}, os.ErrNotExist
}

func (m *memAPFSVolume) ReadFile(_ context.Context, name string, out io.Writer, limit int64) (int64, error) {
	m.mu.Lock()
	data, ok := m.files[name]
	m.mu.Unlock()
	if !ok {
		return 0, os.ErrNotExist
	}
	if int64(len(data)) > limit {
		return 0, io.ErrShortBuffer
	}
	n, err := out.Write(data)
	return int64(n), err
}

func (m *memAPFSVolume) WriteFile(_ context.Context, name string, in io.Reader, size int64, _ uint32) error {
	buf := make([]byte, size)
	if _, err := io.ReadFull(in, buf); err != nil {
		return err
	}
	m.mu.Lock()
	m.files[name] = buf
	m.mu.Unlock()
	return nil
}

func (m *memAPFSVolume) Mkdir(_ context.Context, name string, _ uint32) error {
	m.mu.Lock()
	m.dirs[name] = true
	m.mu.Unlock()
	return nil
}

func (m *memAPFSVolume) Symlink(_ context.Context, name, target string) error {
	m.mu.Lock()
	m.symlinks[name] = target
	m.mu.Unlock()
	return nil
}

func (m *memAPFSVolume) Remove(_ context.Context, name string) error {
	m.mu.Lock()
	delete(m.files, name)
	delete(m.symlinks, name)
	delete(m.dirs, name)
	m.mu.Unlock()
	return nil
}

func (m *memAPFSVolume) Sync(_ context.Context) error {
	m.mu.Lock()
	m.synced = true
	m.mu.Unlock()
	return nil
}

func (m *memAPFSVolume) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return nil
}

func writeMinimalAPFSGPTDisk(t *testing.T, dir string) string {
	t.Helper()
	const sector = 4096
	const totalSectors = 64
	img := make([]byte, totalSectors*sector)
	array := make([]byte, 128*128)
	// Partition 1 = Apple APFS container
	copy(array[0:16], iosbuild.AppleAPFSPartitionTypeGUID[:])
	array[16] = 1
	binary.LittleEndian.PutUint64(array[32:40], 10)
	binary.LittleEndian.PutUint64(array[40:48], 50)
	copy(img[2*sector:], array)
	hdr := img[sector : sector+92]
	copy(hdr[0:8], []byte("EFI PART"))
	binary.LittleEndian.PutUint32(hdr[8:12], 0x00010000)
	binary.LittleEndian.PutUint32(hdr[12:16], 92)
	binary.LittleEndian.PutUint64(hdr[24:32], 1)
	binary.LittleEndian.PutUint64(hdr[32:40], totalSectors-1)
	binary.LittleEndian.PutUint64(hdr[72:80], 2)
	binary.LittleEndian.PutUint32(hdr[80:84], 128)
	binary.LittleEndian.PutUint32(hdr[84:88], 128)
	binary.LittleEndian.PutUint32(hdr[88:92], crc32.ChecksumIEEE(array))
	binary.LittleEndian.PutUint32(hdr[16:20], crc32.ChecksumIEEE(hdr))
	p := filepath.Join(dir, "Disk.img")
	if err := os.WriteFile(p, img, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOfflineAPFSDiscoveryInstallAndDigestVerification(t *testing.T) {
	dir := t.TempDir()
	diskPath := writeMinimalAPFSGPTDisk(t, dir)

	sysVer, err := plist.Marshal(map[string]string{
		"ProductVersion":      "26.6.2",
		"ProductBuildVersion": "23G90",
	}, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	sysVol := newMemAPFSVolume()
	sysVol.files["/System/Library/CoreServices/SystemVersion.plist"] = sysVer
	prebootVol := newMemAPFSVolume()
	prebootVol.dirs["/Cryptexes"] = true
	dataVol := newMemAPFSVolume()
	dataVol.dirs["/mobile"] = true

	vols := map[uint32]*memAPFSVolume{0: sysVol, 1: dataVol, 4: prebootVol}
	opener := func(_ context.Context, _ string, _ bool, part, vol uint32) (OfflineAPFSVolume, error) {
		if part != 1 {
			return nil, os.ErrNotExist
		}
		if v, ok := vols[vol]; ok {
			return v, nil
		}
		return nil, os.ErrNotExist
	}

	payloadDir := filepath.Join(dir, "payload")
	if err := os.MkdirAll(payloadDir, 0o755); err != nil {
		t.Fatal(err)
	}
	blob := bytes.Repeat([]byte("cryptex-chunk-data"), 32768)
	sum := sha256.Sum256(blob)
	if err := os.WriteFile(filepath.Join(payloadDir, "vphoned"), blob, 0o600); err != nil {
		t.Fatal(err)
	}
	payload := InstallPayload{
		Schema:  1,
		Model:   "iPhone17,3",
		Version: "26.6.2",
		Build:   "23G90",
		Directories: []GuestDirectory{
			{Path: "/mnt6/Cryptexes/OS"},
		},
		Files: []iosbuild.GuestFile{
			{Source: "vphoned", Target: "/mnt1/usr/local/bin/vphoned", Bytes: int64(len(blob)), Mode: 0o755, SHA256: hex.EncodeToString(sum[:])},
			{Source: "vphoned", Target: "/mnt6/Cryptexes/OS/cache.bin", Bytes: int64(len(blob)), Mode: 0o644, SHA256: hex.EncodeToString(sum[:])},
		},
		Aliases: []GuestAlias{
			{Path: "/mnt1/usr/lib/libdemo.dylib", Target: "/System/Cryptexes/OS/usr/lib/libdemo.dylib"},
		},
	}

	discovered, err := DiscoverOfflineVolumes(context.Background(), diskPath, payload, opener, 8)
	if err != nil {
		t.Fatalf("DiscoverOfflineVolumes: %v", err)
	}
	if discovered.Partition != 1 || discovered.Volumes["/mnt1"] != 0 || discovered.Volumes["/mnt6"] != 4 {
		t.Fatalf("unexpected volume map: %+v", discovered)
	}

	start := time.Now()
	written, err := InstallPayloadOffline(context.Background(), diskPath, payloadDir, payload, discovered, opener, nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("InstallPayloadOffline: %v", err)
	}
	if written != int64(len(blob)*2) {
		t.Fatalf("written=%d want %d", written, len(blob)*2)
	}
	if !bytes.Equal(sysVol.files["/usr/local/bin/vphoned"], blob) {
		t.Fatal("vphoned missing in system volume")
	}
	if !bytes.Equal(prebootVol.files["/Cryptexes/OS/cache.bin"], blob) {
		t.Fatal("cache.bin missing in preboot volume")
	}
	if sysVol.symlinks["/usr/lib/libdemo.dylib"] != "/System/Cryptexes/OS/usr/lib/libdemo.dylib" {
		t.Fatal("alias symlink not written")
	}
	if !sysVol.synced || !prebootVol.synced {
		t.Fatal("volumes were not synced")
	}
	t.Logf("Offline APFS direct install verified %d bytes in %v", written, elapsed)

	// Verify digest mismatch is rejected.
	badPayload := payload
	badPayload.Files = []iosbuild.GuestFile{{
		Source: "vphoned", Target: "/mnt1/usr/local/bin/bad", Bytes: int64(len(blob)), Mode: 0o644,
		SHA256: strings.Repeat("0", 64),
	}}
	if _, err := InstallPayloadOffline(context.Background(), diskPath, payloadDir, badPayload, discovered, opener, nil); err == nil {
		t.Fatal("accepted SHA-256 digest mismatch")
	}
}
