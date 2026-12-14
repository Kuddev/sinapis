package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCapabilitiesDoNotInventFramesOrSnapshots(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "manifest.json"), []byte(`{"schema":1,"capabilities":{"graphics":false}}`), 0600)
	caps := Capabilities("sinapis-ios", root)
	if caps["start"].Available || caps["frames.shm"].Available || caps["snapshot.full"].Available || caps["input.text"].Available {
		t.Fatal("unimplemented native capability advertised", caps)
	}
	if !caps["pause"].Available || !caps["agent.vsock"].Available {
		t.Fatal("implemented transport missing")
	}
	if Capabilities("vphone-cli", "")["pause"].Available {
		t.Fatal("unimplemented VZ pause advertised")
	}
	if Capabilities("unknown", "")["start"].Available {
		t.Fatal("unknown engine accepted")
	}
}

func TestPhoneKeyboardRequiresVerifiedManifest(t *testing.T) {
	root := t.TempDir()
	for _, enabled := range []bool{false, true} {
		data := `{"schema":1,"capabilities":{"board":"vresearch101","cpu":"apple-gxf","accelerator":"tcg","graphics":true,"frames_shm":true,"input_touch":true`
		if enabled {
			data += `,"input_keyboard":true`
		}
		if err := os.WriteFile(filepath.Join(root, "manifest.json"), []byte(data+`}}`), 0600); err != nil {
			t.Fatal(err)
		}
		caps := Capabilities("sinapis-ios", root)
		if caps["input.keyboard"].Available != enabled || caps["input.text"].Available {
			t.Fatal(caps)
		}
	}
}

func TestNativeDisplayCapabilitiesRequireRuntimeManifest(t *testing.T) {
	root := t.TempDir()
	for _, input := range []string{
		`{"schema":1,"capabilities":{"graphics":true}}`,
		`{"schema":1,"capabilities":{"graphics":false,"frames_shm":true}}`,
	} {
		os.WriteFile(filepath.Join(root, "manifest.json"), []byte(input), 0600)
		if Capabilities("sinapis-ios", root)["console.embed"].Available {
			t.Fatal("partial runtime advertised an embedded display")
		}
	}
	os.WriteFile(filepath.Join(root, "manifest.json"), []byte(`{"schema":1,"capabilities":{"graphics":true,"frames_shm":true}}`), 0600)
	caps := Capabilities("sinapis-ios", root)
	if !caps["console.embed"].Available || caps["input.touch"].Available || caps["input.keyboard"].Available {
		t.Fatal("display support invented guest input", caps)
	}
}
