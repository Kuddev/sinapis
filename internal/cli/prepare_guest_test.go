package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFetchCryptexCLIValidatesBeforeNetwork(t *testing.T) {
	var out, logs bytes.Buffer
	run := func(args ...string) error {
		return Run(t.Context(), append([]string{"ios", "fetch-cryptex"}, args...), &out, &logs)
	}
	if err := run("--help"); err != nil || !strings.Contains(logs.String(), "-directory") {
		t.Fatal(logs.String(), err)
	}
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{}, {"--version", "26.6.2"}, {"--directory", "new"},
		{"--version", "26.6.2", "--directory", "new", "--timeout", "0"},
		{"--version", "unsupported", "--directory", "new"}} {
		if err := run(args...); err == nil {
			t.Fatal("accepted invalid arguments", args)
		}
	}
	if err := run("--version", "26.6.2", "--directory", "."); err == nil || !strings.Contains(err.Error(), "BuildManifest.plist") {
		t.Fatal("accepted incomplete local directory", err)
	}
	if entries, err := os.ReadDir("."); err != nil || len(entries) != 0 || out.Len() != 0 {
		t.Fatal("modified local directory or reported success", entries, err, out.String())
	}
}

func TestStageGraphicsCLI(t *testing.T) {
	var out, logs bytes.Buffer
	run := func(args ...string) error {
		return Run(t.Context(), append([]string{"ios", "stage-graphics"}, args...), &out, &logs)
	}
	if err := run("--help"); err != nil || !strings.Contains(logs.String(), "-resources") {
		t.Fatal(logs.String(), err)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile("resources.zip", []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--image", "image", "--apfs-helper", "helper", "--directory", "."}
	if err := run(args...); err == nil || !strings.Contains(err.Error(), "--resources") {
		t.Fatal(err)
	}
	if err := run(append(args, "--resources", "resources.zip")...); err == nil || !strings.Contains(err.Error(), "VPhone-2.17.1.zip") || out.Len() != 0 {
		t.Fatal(out.String(), err)
	}
	if err := run(append(args, "--resources", "resources.zip", "--payload", "base.json")...); err == nil || !strings.Contains(err.Error(), "signer") {
		t.Fatal("accepted an unsigned payload addition", err)
	}
}

func TestPayloadDeltaCLI(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, command := range []string{"export-delta", "apply-delta"} {
		var out, logs bytes.Buffer
		run := func(args ...string) error {
			return Run(t.Context(), append([]string{"ios", command}, args...), &out, &logs)
		}
		if err := run("--help"); err != nil || !strings.Contains(logs.String(), "-base") {
			t.Fatal(command, logs.String(), err)
		}
		flags := []string{"--base", "base.json", "--directory", "delta"}
		if command == "export-delta" {
			flags = append(flags, "--payload", "full.json")
		} else {
			flags = append(flags, "--output", "new.json", "--sha256", strings.Repeat("0", 64))
		}
		for _, args := range [][]string{nil, flags[:len(flags)-2], append(flags, "--timeout", "0"), append(flags, "extra")} {
			if err := run(args...); err == nil || !strings.Contains(err.Error(), command) {
				t.Fatal(args, err)
			}
		}
		if err := run(flags...); err == nil || out.Len() != 0 {
			t.Fatal(command, err, out.String())
		}
	}
}

func TestVerifyArtifactsCLI(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, logs bytes.Buffer
	run := func(args ...string) error {
		return Run(t.Context(), append([]string{"ios", "verify-artifacts"}, args...), &out, &logs)
	}
	if err := run("--help"); err != nil || !strings.Contains(logs.String(), "-task-dir") {
		t.Fatal(logs.String(), err)
	}
	flags := []string{"--task-dir", ".", "--payload", "missing.json", "--restore-directory", "restore"}
	for _, args := range [][]string{nil, flags[:4], append(flags, "--timeout", "0"), append(flags, "extra")} {
		if err := run(args...); err == nil || !strings.Contains(err.Error(), "verify-artifacts") {
			t.Fatal(args, err)
		}
	}
	if err := run(flags...); err == nil || !strings.Contains(err.Error(), "missing.json") {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir("."); err != nil || len(entries) != 0 || out.Len() != 0 {
		t.Fatal(entries, err, out.String())
	}
}

func TestStageAgentCLI(t *testing.T) {
	var out, logs bytes.Buffer
	run := func(args ...string) error {
		return Run(t.Context(), append([]string{"ios", "stage-agent"}, args...), &out, &logs)
	}
	if err := run("--help"); err != nil || !strings.Contains(logs.String(), "-originals") {
		t.Fatal(logs.String(), err)
	}
	t.Chdir(t.TempDir())
	flags := []string{"--resources", "vphone.zip", "--originals", ".", "--output", "agent.json"}
	for _, args := range [][]string{nil, flags[:4], append(flags, "--timeout", "0"), append(flags, "extra")} {
		if err := run(args...); err == nil || !strings.Contains(err.Error(), "--resources") {
			t.Fatal(args, err)
		}
	}
	if err := run(flags...); err == nil || !strings.Contains(err.Error(), "vphone.zip") || out.Len() != 0 {
		t.Fatal(out.String(), err)
	}
}

func TestCaptureOriginalsCLI(t *testing.T) {
	var out, logs bytes.Buffer
	run := func(args ...string) error {
		return Run(t.Context(), append([]string{"ios", "capture-originals"}, args...), &out, &logs)
	}
	if err := run("--help"); err != nil || !strings.Contains(logs.String(), "-apfs-helper") {
		t.Fatal(logs.String(), err)
	}
	for _, args := range [][]string{{}, {"--vm", "vm", "--directory", "."}, {"--vm", "vm", "--directory", ".", "--apfs-helper", "test", "--timeout", "0"}} {
		if err := run(args...); err == nil {
			t.Fatal("accepted invalid arguments", args)
		}
	}
	t.Chdir(t.TempDir())
	if err := os.Mkdir("vm", 0700); err != nil {
		t.Fatal(err)
	}
	err := run("--vm", "vm", "--directory", ".", "--apfs-helper", "test")
	if err == nil || !strings.Contains(err.Error(), "Disk.img") || out.Len() != 0 {
		t.Fatal(out.String(), err)
	}
}

func TestExtractCryptexCLIValidatesBeforeHelper(t *testing.T) {
	var out, logs bytes.Buffer
	run := func(args ...string) error {
		return Run(t.Context(), append([]string{"ios", "extract-cryptex"}, args...), &out, &logs)
	}
	if err := run("--help"); err != nil || !strings.Contains(logs.String(), "-apfs-helper") {
		t.Fatal(logs.String(), err)
	}
	t.Chdir(t.TempDir())
	flags := []string{"--image", "raw", "--apfs-helper", "absent", "--output", "new.json"}
	for _, extra := range [][]string{{}, {"--kind", "invalid"}, {"--kind", "system", "--sha256", "bad"},
		{"--kind", "app", "--zstd", "--stream"},
		{"--kind", "app", "--timeout", "0"}, {"--kind", "app", "extra"}} {
		if err := run(append(flags, extra...)...); err == nil {
			t.Fatal("invalid flags accepted", extra)
		}
	}
	if err := run(append(flags, "--kind", "app")...); err == nil || !strings.Contains(err.Error(), "raw") {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir("."); err != nil || len(entries) != 0 || out.Len() != 0 {
		t.Fatal(entries, err, out.String())
	}
}

func TestPrepareGuestCLIValidatesFlagsAndResolvesLocalPaths(t *testing.T) {
	var out, logs bytes.Buffer
	if err := Run(context.Background(), []string{"ios", "prepare-guest", "--help"}, &out, &logs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "-originals") || !strings.Contains(logs.String(), "-firmware-helper") {
		t.Fatal("missing preparation help", logs.String())
	}
	for _, args := range [][]string{{}, {"--timeout", "0"}, {"unexpected"}, {"--payload", "base.json"}} {
		if err := Run(context.Background(), append([]string{"ios", "prepare-guest"}, args...), &out, &logs); err == nil {
			t.Fatal("invalid preparation arguments accepted", args)
		}
	}
	root := t.TempDir()
	t.Chdir(root)
	if err := os.WriteFile(filepath.Join(root, "base.json"), []byte(`{"schema":1,"model":"unsupported"}`), 0600); err != nil {
		t.Fatal(err)
	}
	err := Run(context.Background(), []string{"ios", "prepare-guest", "--payload", "base.json", "--originals", ".", "--firmware-helper", "helper", "--donor", "donor", "--output", "final.json"}, &out, &logs)
	if err == nil || !strings.Contains(err.Error(), "supports iPhone17,3") {
		t.Fatal("relative CLI paths did not reach payload validation", err)
	}
	if out.Len() != 0 {
		t.Fatal("failed preparation emitted a success result", out.String())
	}
}
