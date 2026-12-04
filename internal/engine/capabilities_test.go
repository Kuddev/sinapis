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
