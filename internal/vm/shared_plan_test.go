package vm

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/sparse"
)

func TestThinAllocation(t *testing.T) {
	for _, tc := range []struct {
		writes   int64
		clusters uint64
	}{{0, 4}, {1, 6}, {65536, 6}, {65537, 7}, {512 << 20, 8197}, {(512 << 20) + 1, 8199}} {
		if got := thinBytes(64<<30, uint64(tc.writes)); got != tc.clusters<<16 {
			t.Fatal(tc, got)
		}
	}
}

func TestSharedDiskRejectsUnsafeInput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Disk.img")
	if err := sparse.Create(path, 64<<30); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ virtual, writes int64 }{{64 << 30, 0}, {32 << 30, 0}, {64 << 30, -1}, {64 << 30, 65 << 30}} {
		if _, err := PlanSharedDisk(t.Context(), dir, t.TempDir(), "", tc.virtual, tc.writes); err == nil {
			t.Fatal(tc)
		}
	}
}

func TestQEMUSharedDisk(t *testing.T) {
	img := os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if img == "" {
		t.Skip("requires qemu-img")
	}
	for _, format := range []string{"raw", "qcow2"} {
		t.Run(format, func(t *testing.T) {
			src, parent := t.TempDir(), t.TempDir()
			name := "Disk.img"
			if format == "qcow2" {
				name = PackedBase
			}
			path := filepath.Join(src, name)
			if out, err := exec.CommandContext(t.Context(), img, "create", "-f", format, path, "64G").CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
			if err := os.Chmod(path, 0400); err != nil {
				t.Fatal(err)
			}
			plan, err := PlanSharedDisk(t.Context(), src, parent, filepath.Dir(img), 64<<30, 2<<20)
			if err != nil {
				t.Fatal(err)
			}
			stage, cleanup, err := plan.NewStage(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			orig, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			linked, err := os.Stat(filepath.Join(stage, name))
			if err != nil || !os.SameFile(orig, linked) {
				t.Fatal("template not shared", err)
			}
			usage := MeasureDiskUsage(stage)
			if usage.PrivateLayerBytes == nil || *usage.PrivateLayerBytes <= 0 || uint64(*usage.PrivateLayerBytes) > plan.RequiredBytes() {
				t.Fatal(usage)
			}
			t.Logf("%s virtual=64GiB private=%d budget=%d", format, *usage.PrivateLayerBytes, plan.RequiredBytes())
			if err := os.Remove(filepath.Join(stage, overlayName)); err != nil {
				t.Fatal(err)
			}
			if CheckRawLayout(stage) == nil {
				t.Fatal("raw fallback after losing leaf")
			}
			if err := cleanup(); err != nil {
				t.Fatal(err)
			}
			if st, err := os.Stat(path); err != nil || st.Mode().Perm()&0222 != 0 {
				t.Fatal("template changed", err)
			}
			if err := os.Chmod(path, 0600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := plan.NewStage(t.Context()); err == nil {
				t.Fatal("accepted writable template")
			}
		})
	}
}

func TestCompressionTypeGuard(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, PackedBase)
	b := make([]byte, 112)
	copy(b, "QFI\xfb")
	b[7], b[23], b[27], b[103] = 3, 16, 1, 112
	for _, tc := range []struct {
		length, bit, codec byte
		valid              bool
	}{
		{104, 0, 1, true}, {104, 8, 1, false}, {112, 8, 1, true}, {112, 0, 0, true}, {112, 8, 0, false}, {112, 0, 1, false}, {112, 8, 2, false}, {105, 8, 1, false},
	} {
		b[103], b[79], b[104] = tc.length, tc.bit, tc.codec
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := FindDiskBase(dir); (err == nil) != tc.valid {
			t.Fatal(tc, err)
		}
	}
}

func TestQEMUCompressedSharedUnmap(t *testing.T) {
	img, qio := os.Getenv("SINAPIS_TEST_QEMU_IMG"), os.Getenv("SINAPIS_TEST_QEMU_IO")
	if img == "" || qio == "" {
		t.Skip("requires qemu-img and qemu-io")
	}
	for _, codec := range []string{"zlib", "zstd"} {
		t.Run(codec, func(t *testing.T) {
			src, parent := t.TempDir(), t.TempDir()
			run := func(dir, tool string, args ...string) {
				t.Helper()
				if _, err := imageCommand(t.Context(), dir, tool, args...); err != nil {
					t.Fatal(args, err)
				}
			}
			run(src, img, "create", "-f", "raw", "source", "2G")
			run(src, qio, "-f", "raw", "-c", "write -P 0x56 0 2M", "source")
			run(src, img, "convert", "-c", "-f", "raw", "-O", "qcow2", "-o", "compression_type="+codec, "source", PackedBase)
			base := filepath.Join(src, PackedBase)
			if err := os.Chmod(base, 0400); err != nil {
				t.Fatal(err)
			}
			plan, err := PlanSharedDisk(t.Context(), src, parent, filepath.Dir(img), 2<<30, 8<<20)
			if err != nil {
				t.Fatal(err)
			}
			a, cleanA, err := plan.NewStage(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer cleanA()
			b, cleanB, err := plan.NewStage(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer cleanB()
			footprint := func() int64 {
				usage := MeasureDiskUsage(a)
				if usage.PrivateLayerBytes == nil || usage.SharedBaseBytes == nil || *usage.SharedBaseBytes >= 2<<20 {
					t.Fatal(usage)
				}
				return *usage.PrivateLayerBytes
			}
			initial := footprint()
			const options = "driver=qcow2,file.driver=file,file.filename=Disk.qcow2,discard=unmap,detect-zeroes=unmap"
			run(a, qio, "--image-opts", "-c", "write -P 0x42 0 8M", options)
			filled := footprint()
			run(a, qio, "--image-opts", "-c", "write -P 0 0 4M", "-c", "discard 4M 4M", options)
			after := footprint()
			t.Logf("virtual=2GiB private=%d filled=%d unmapped=%d", initial, filled, after)
			if filled < initial+(7<<20) || after >= filled {
				t.Fatal("unmap failed to reclaim private clusters")
			}
			run(a, qio, "-r", "-f", "qcow2", "-c", "read -P 0 0 8M", overlayName)
			run(b, qio, "-r", "-f", "qcow2", "-c", "read -P 0x56 0 2M", overlayName)
			run(src, img, "compare", "-q", "-f", "raw", "-F", "qcow2", "source", PackedBase)
			run(a, img, "check", "-f", "qcow2", overlayName)
		})
	}
}

func TestLinkBootPayload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "boot.payload")
	if err := os.WriteFile(path, []byte("boot"), 0600); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	alias := filepath.Join(dir, "another")
	if err := os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	if LinkBootPayload(t.TempDir(), path, st) == nil {
		t.Fatal("sealed external alias")
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		stage := t.TempDir()
		st, _ = os.Stat(path)
		if err := LinkBootPayload(stage, path, st); err != nil {
			t.Fatal(err)
		}
		linked, err := os.Stat(filepath.Join(stage, "boot.payload"))
		if err != nil || !os.SameFile(linked, st) || linked.Mode().Perm()&0222 != 0 {
			t.Fatal(err)
		}
		if err := removeDiskTree(stage, "boot.payload"); err != nil {
			t.Fatal(err)
		}
	}
}
