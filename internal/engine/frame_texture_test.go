package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestWindowsFrameEnv(t *testing.T) {
	t.Setenv("SINAPIS_D3D11_SHARED", "0")
	const key = "SINAPIS_D3D11_SHARED="
	var inherited exec.Cmd
	configureWindowsFrameTextures(&inherited, "amd64")
	if !slices.Contains(inherited.Env, key+"0") {
		t.Fatal("lost inherited opt-out")
	}
	for _, tc := range []struct {
		arch string
		env  []string
		want string
	}{
		{"amd64", nil, "1"},
		{"arm64", []string{key}, "1"},
		{"amd64", []string{key + "auto"}, "1"},
		{"amd64", []string{key + "1"}, "1"},
		{"arm64", []string{key + "0"}, "0"},
		{"amd64", []string{key + "1", "sinapis_d3d11_shared=0"}, "0"},
		{"amd64", []string{key + "invalid"}, "0"},
		{"386", nil, "0"},
	} {
		base := []string{"SINAPIS_FRAME_TEXTURES=3", "REIMS_VGPU_WINDOW=0", "SINAPIS_FRAME_TEXTURES=2"}
		cmd := exec.Cmd{Env: append(slices.Clone(base), tc.env...)}
		configureWindowsFrameTextures(&cmd, tc.arch)
		if !slices.Equal(cmd.Env, append(base, key+tc.want)) {
			t.Errorf("%s %q: got %q, want %s%s", tc.arch, tc.env, cmd.Env, key, tc.want)
		}
	}
}

func TestFrameTextureRequestDoesNotAdvertiseGPU(t *testing.T) {
	t.Setenv("SINAPIS_D3D11_SHARED", "1")
	dir := t.TempDir()
	manifest := `{"schema":1,"platform":"windows-amd64","capabilities":{"graphics":true,"frames_shm":true}}`
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	caps := Capabilities("sinapis-ios", dir)
	if !caps["frames.shm"].Available || !caps["console.embed"].Available || caps["frames.gpu"].Available || caps["gpu.accel"].Available {
		t.Fatal("texture request changed the advertised display capabilities", caps)
	}
}
