package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestPrepareNativeFrameTextures(t *testing.T) {
	t.Setenv("SINAPIS_ACCELERATOR", "tcg")
	t.Setenv("SINAPIS_PIPELINE_CACHE_DIR", "off")
	dir := t.TempDir()
	for name, value := range map[string]string{
		filepath.Base(engine.NativeExecutable(dir)): "fixture",
		"OpenAVB.bin": "", "OpenSEP.bin": "", "Disk.img": "", "nvram.bin": "",
		"ecid": "0x42", "gfx-res": "390x844",
		"manifest.json": `{"schema":1,"capabilities":{"graphics":true,"frames_shm":true}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const key = "SINAPIS_D3D11_SHARED"
	for _, setting := range []string{"", "0", "1"} {
		t.Setenv(key, setting)
		spec := vm.Spec{Name: "device", Engine: "sinapis-ios", Directory: dir, Runtime: dir, CID: 3, MemoryGiB: 2}
		const control = "tcp://127.0.0.1:1338"
		cmd, channels, err := prepareNative(&spec, control, 1)
		if err != nil {
			t.Fatal(err)
		}
		channels.Close()
		if channels.displayQMP == "" || channels.displayQMP == control ||
			!slices.Contains(cmd.Args, "chardev=qmp,mode=control") || !slices.Contains(cmd.Args, "chardev=f7-qmp,mode=control") {
			t.Fatal("F7 and lifecycle monitors must use independent sockets", cmd.Args)
		}
		want := setting
		if runtime.GOOS == "windows" {
			want = "0"
			if setting != "0" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") {
				want = "1"
			}
		}
		env := cmd.Environ()
		for _, entry := range []string{key + "=" + want, "SINAPIS_FRAME_TEXTURES=2", "REIMS_VGPU_WINDOW=0", "SINAPIS_PIPELINE_CACHE_DIR=off"} {
			if !slices.Contains(env, entry) {
				t.Errorf("setting %q: engine command missing %s", setting, entry)
			}
		}
		if os.Getenv(key) != setting {
			t.Fatal("changed the daemon environment")
		}
	}
}
