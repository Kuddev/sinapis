package audit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditChainAcrossRotationRestartAndTampering(t *testing.T) {
	root := t.TempDir()
	w, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := Open(root); err == nil {
		second.Close()
		t.Fatal("second writer accepted")
	}
	if err = w.Append(Entry{Actor: "ui", Action: "start", Target: "vm", Result: "accepted"}); err != nil {
		t.Fatal(err)
	}
	w.bytes = RotationBytes
	if err = w.Append(Entry{Actor: "ui", Action: "start", Target: "vm", Result: "completed"}); err != nil {
		t.Fatal(err)
	}
	w.Close()
	w, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err = w.Append(Entry{Actor: "ui", Action: "stop", Target: "vm", Result: "accepted"}); err != nil {
		t.Fatal(err)
	}
	w.Close()
	path := filepath.Join(root, "00000000000000000001.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(string(data), "accepted", "tampered", 1)
	if err = os.WriteFile(path, []byte(changed), 0600); err != nil {
		t.Fatal(err)
	}
	if w, err = Open(root); err == nil {
		w.Close()
		t.Fatal("modified chain accepted")
	}
}
