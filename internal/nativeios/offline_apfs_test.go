package nativeios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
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
	onClose  func()
}

func BenchmarkOfflineAPFSWrite(b *testing.B) {
	helper, fixture := os.Getenv("SINAPIS_TEST_APFS_HELPER"), os.Getenv("SINAPIS_TEST_APFS_IMAGE")
	if helper == "" || fixture == "" {
		b.Skip("requires SINAPIS_TEST_APFS_HELPER and a blank SINAPIS_TEST_APFS_IMAGE")
	}
	image := filepath.Join(b.TempDir(), "offline.apfs")
	source, err := os.Open(fixture)
	if err != nil {
		b.Fatal(err)
	}
	defer source.Close()
	copyFile, err := os.OpenFile(image, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		b.Fatal(err)
	}
	_, err = io.Copy(copyFile, source)
	if closeErr := copyFile.Close(); err != nil || closeErr != nil {
		b.Fatal(err, closeErr)
	}
	ctx := b.Context()
	volume, err := iosbuild.OpenAPFSImage(ctx, helper, image, true)
	if err != nil {
		b.Fatal(err)
	}
	defer volume.Abort()
	payload := bytes.Repeat([]byte("sinapis-offline!"), 1<<16)
	size := int64(len(payload))
	const name = "/offline-payload"
	b.SetBytes(size)
	b.ReportAllocs()
	for b.Loop() {
		payload[0]++
		if err := volume.WriteFile(ctx, name, bytes.NewReader(payload), size, 0600); err != nil {
			b.Fatal(err)
		}
	}
	if err := volume.Close(); err != nil {
		b.Fatal(err)
	}
	check, err := iosbuild.OpenAPFSImage(ctx, helper, image, false)
	if err != nil {
		b.Fatal(err)
	}
	defer check.Abort()
	var recovered bytes.Buffer
	if count, err := check.ReadFile(ctx, name, &recovered, size); err != nil || count != size || !bytes.Equal(payload, recovered.Bytes()) {
		b.Fatalf("reopened payload: size=%d, error=%v", count, err)
	}
	if err := check.Close(); err != nil {
		b.Fatal(err)
	}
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

func (m *memAPFSVolume) Readlink(_ context.Context, name string) (string, error) {
	m.mu.Lock()
	target, ok := m.symlinks[name]
	m.mu.Unlock()
	if !ok {
		return "", os.ErrNotExist
	}
	return target, nil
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

func (m *memAPFSVolume) Rename(_ context.Context, oldName, newName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.files[oldName]
	if !ok {
		return os.ErrNotExist
	}
	delete(m.files, oldName)
	m.files[newName] = data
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
	cb := m.onClose
	m.onClose = nil
	m.mu.Unlock()
	if cb != nil {
		cb()
	}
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

type countedAPFSVolume struct {
	*memAPFSVolume
	mkdirs map[string]int
}

func (v countedAPFSVolume) Mkdir(ctx context.Context, name string, mode uint32) error {
	v.mkdirs[name]++
	if _, linked := v.symlinks[name]; linked {
		return os.ErrInvalid
	}
	return v.memAPFSVolume.Mkdir(ctx, name, mode)
}

func TestOfflineDirectoriesVerifiedOncePerVolumeSession(t *testing.T) {
	v := countedAPFSVolume{newMemAPFSVolume(), map[string]int{}}
	work := &volumeWork{
		dirs:    []GuestDirectory{{Path: "/mnt1/usr/lib"}, {Path: "/mnt1/usr/lib/a"}, {Path: "/mnt1/usr/lib/b"}},
		aliases: []GuestAlias{{Path: "/mnt1/usr/lib/b/link", Target: "../a"}},
	}
	run := func() error {
		_, err := applyOfflineVolumeWork(t.Context(), v, nil, work, 0, 0, nil)
		return err
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"/usr", "/usr/lib", "/usr/lib/a", "/usr/lib/b"} {
		if v.mkdirs[dir] != 1 {
			t.Fatal(v.mkdirs)
		}
	}
	v.symlinks["/usr"] = "/another"
	if err := run(); !errors.Is(err, os.ErrInvalid) || v.mkdirs["/usr"] != 2 || v.mkdirs["/usr/lib"] != 1 {
		t.Fatal("reused a verified path across sessions", v.mkdirs, err)
	}
}

func TestOfflineMountBeforeOpeningStreamedVolume(t *testing.T) {
	pins := cryptex23G90()
	p := InstallPayload{Schema: 1, Model: pins.Model, Build: pins.Build, Version: pins.Version}
	app, err := (CryptexExtractionOptions{Kind: "app"}).volume()
	if err != nil {
		t.Fatal(err)
	}
	p.Directories = []GuestDirectory{{Path: app.target}}
	for i := range app.files {
		member := fmt.Sprintf("/file%d", i)
		p.Files = append(p.Files, iosbuild.GuestFile{
			Source: "cryptex-app-123/volume.apfs", Target: app.target + member, APFSPath: member, Mode: 0644,
		})
	}
	p.Files[0].Bytes = app.contentBytes
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper")
	vols := OfflineVolumeMap{Volumes: map[string]uint32{"/mnt1": 0}}
	sealed := errors.New("sealed volume")
	var opened int
	target := newMemAPFSVolume()
	open := func(context.Context, string, bool, iosbuild.GPTPartition, uint32) (OfflineAPFSVolume, error) {
		opened++
		if opened == 1 {
			return nil, sealed
		}
		return target, nil
	}
	install := func() error {
		n, err := InstallPayloadOffline(t.Context(), "disk", dir, helper, p, vols, open, nil)
		if n != 0 || err == nil {
			t.Fatal(n, err)
		}
		return err
	}
	// Resolve the complete mount plan before opening any writable volume.
	p.Directories = append(p.Directories, GuestDirectory{Path: "/mnt6/boot"})
	if err := install(); opened != 0 || !strings.Contains(err.Error(), "not mapped") {
		t.Fatal(err, opened)
	}
	p.Directories = p.Directories[:1]
	if err := install(); !errors.Is(err, sealed) || opened != 1 {
		t.Fatal(err, opened)
	}
	// A successful mount must still validate the source before creating even a parent directory.
	write(t, filepath.Join(dir, filepath.FromSlash(p.Files[0].Source)), []byte("corrupt"))
	if err := install(); opened != 2 || !target.closed || len(target.dirs) != 1 || len(target.files) != 0 {
		t.Fatal(err, opened, target)
	}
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
	// Realistic iOS Preboot layout: top-level <boot-uuid> directory, no /Cryptexes.
	prebootVol.dirs["/AABBCCDD-1122-3344-5566-77889900AABB"] = true
	dataVol := newMemAPFSVolume()
	dataVol.dirs["/mobile"] = true

	var activeWritable int
	vols := map[uint32]*memAPFSVolume{0: sysVol, 1: dataVol, 4: prebootVol}
	opener := func(_ context.Context, _ string, writable bool, part iosbuild.GPTPartition, vol uint32) (OfflineAPFSVolume, error) {
		if part.Index != 1 {
			return nil, os.ErrNotExist
		}
		if off, sz, ok := part.ByteRange(); !ok || off != 10*4096 || sz != 41*4096 {
			return nil, errors.New("unexpected partition byte range")
		}
		v, ok := vols[vol]
		if !ok {
			return nil, os.ErrNotExist
		}
		if writable {
			if activeWritable > 0 {
				t.Errorf("concurrent writable APFS volume open detected (active=%d)", activeWritable)
				return nil, errors.New("container already locked")
			}
			activeWritable++
			v.onClose = func() { activeWritable-- }
		}
		return v, nil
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
			{Path: "/mnt6/AABBCCDD-1122-3344-5566-77889900AABB/usr/standalone/firmware"},
		},
		Files: []iosbuild.GuestFile{
			{Source: "vphoned", Target: "/mnt1/usr/local/bin/vphoned", Bytes: int64(len(blob)), Mode: 0o755, SHA256: hex.EncodeToString(sum[:])},
			{Source: "vphoned", Target: "/mnt6/AABBCCDD-1122-3344-5566-77889900AABB/usr/standalone/firmware/devicetree.img4", Bytes: int64(len(blob)), Mode: 0o644, SHA256: hex.EncodeToString(sum[:])},
		},
		Aliases: []GuestAlias{
			{Path: "/mnt1/usr/lib/libdemo.dylib", Target: "/System/Cryptexes/OS/usr/lib/libdemo.dylib"},
		},
	}

	discovered, err := DiscoverOfflineVolumes(context.Background(), diskPath, payload, opener, 8)
	if err != nil {
		t.Fatalf("DiscoverOfflineVolumes: %v", err)
	}
	if discovered.Partition.Index != 1 || discovered.Volumes["/mnt1"] != 0 || discovered.Volumes["/mnt6"] != 4 {
		t.Fatalf("unexpected volume map: %+v", discovered)
	}

	start := time.Now()
	written, err := InstallPayloadOffline(context.Background(), diskPath, payloadDir, "", payload, discovered, opener, nil)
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
	if !bytes.Equal(prebootVol.files["/AABBCCDD-1122-3344-5566-77889900AABB/usr/standalone/firmware/devicetree.img4"], blob) {
		t.Fatal("devicetree missing in preboot volume")
	}
	if sysVol.symlinks["/usr/lib/libdemo.dylib"] != "/System/Cryptexes/OS/usr/lib/libdemo.dylib" {
		t.Fatal("alias symlink not written")
	}
	if !sysVol.synced || !prebootVol.synced {
		t.Fatal("volumes were not synced")
	}
	t.Logf("Offline APFS direct install verified %d bytes in %v", written, elapsed)

	// Re-running with identical SHA256 should succeed idempotently.
	if _, err := InstallPayloadOffline(context.Background(), diskPath, payloadDir, "", payload, discovered, opener, nil); err != nil {
		t.Fatalf("idempotent re-install failed: %v", err)
	}

	// Refuse overwriting unexpected existing file when PreviousSHA256 is empty.
	sysVol.files["/usr/local/bin/existing"] = []byte("stock-content")
	overwritePayload := payload
	overwritePayload.Directories = nil
	overwritePayload.Aliases = nil
	overwritePayload.Files = []iosbuild.GuestFile{{
		Source: "vphoned", Target: "/mnt1/usr/local/bin/existing", Bytes: int64(len(blob)), Mode: 0o644,
		SHA256: hex.EncodeToString(sum[:]),
	}}
	if _, err := InstallPayloadOffline(context.Background(), diskPath, payloadDir, "", overwritePayload, discovered, opener, nil); err == nil {
		t.Fatal("overwrote existing file without PreviousSHA256")
	}

	// Verify digest mismatch is rejected and leaves no partial file or corrupted original.
	badPayload := overwritePayload
	badPayload.Files = []iosbuild.GuestFile{{
		Source: "vphoned", Target: "/mnt1/usr/local/bin/bad", Bytes: int64(len(blob)), Mode: 0o644,
		SHA256: strings.Repeat("0", 64),
	}}
	if _, err := InstallPayloadOffline(context.Background(), diskPath, payloadDir, "", badPayload, discovered, opener, nil); err == nil {
		t.Fatal("accepted SHA-256 digest mismatch")
	}
	if _, exists := sysVol.files["/usr/local/bin/bad"]; exists {
		t.Fatal("failed write left destination file behind")
	}
}
