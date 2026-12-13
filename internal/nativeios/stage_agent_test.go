package nativeios

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/iosbuild"
	"howett.net/plist"
)

func agentFixture(t *testing.T) (agentSource, AgentStageOptions) {
	t.Helper()
	dir := t.TempDir()
	o := AgentStageOptions{Resources: filepath.Join(dir, "resources.zip"), Originals: dir, Output: filepath.Join(t.TempDir(), "agent.json")}
	pin := func(name string, mode os.FileMode, data []byte) guestMember {
		h := sha256.Sum256(data)
		return guestMember{name, int64(len(data)), mode, hex.EncodeToString(h[:])}
	}
	cache, err := plist.Marshal(map[string]any{
		"LaunchDaemons": map[string]any{"/existing.plist": map[string]any{"Label": "existing"}},
		"Other":         []any{true, "a", []byte{1, 2, 3}, 42.5},
	}, plist.BinaryFormat)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, guestServiceCache), cache)
	job, err := plist.Marshal(map[string]any{"Label": "com.vphone.vphoned", "ProgramArguments": []string{"/usr/bin/vphoned"}}, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	member := func(name string, mode os.FileMode, data []byte) guestMember {
		w, err := z.Create(guestResourcePrefix + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
		return pin(name, mode, data)
	}
	t.Setenv("SINAPIS_IOS_GUEST_DIR", dir)
	write(t, filepath.Join(dir, "vphoned"), []byte("agent"))
	member("vphoned", 0755, []byte("stock"))
	s := agentSource{
		cacheHash:  pin("cache", 0644, cache).sum,
		executable: pin("vphoned", 0755, []byte("agent")),
		job:        member("vphoned.plist", 0644, job),
		swift:      member("libswiftCompatibilitySpan.dylib", 0755, []byte("swift")),
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	s.archive = pin("resources.zip", 0, buf.Bytes())
	write(t, o.Resources, buf.Bytes())
	return s, o
}

func TestStageAgent(t *testing.T) {
	s, o := agentFixture(t)
	ctx, dir := t.Context(), filepath.Dir(o.Output)
	p, err := readBulkManifest(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	seed := []byte("base")
	h := sha256.Sum256(seed)
	p.Files = []iosbuild.GuestFile{{Source: "base", Target: "/mnt1/usr/lib/base", SHA256: hex.EncodeToString(h[:]), Bytes: int64(len(seed)), Mode: 0644}}
	write(t, filepath.Join(dir, "base"), seed)
	o.BaseManifest = filepath.Join(dir, "base.json")
	if err := writeJSON(o.BaseManifest, p); err != nil {
		t.Fatal(err)
	}
	got, err := s.stage(ctx, o)
	if err != nil || got.Manifest != o.Output || got.Files != 5 {
		t.Fatal(got, err)
	}
	out, err := readBulkManifest(dir, o.Output)
	if err != nil || len(out.Files) != 5 || !reflect.DeepEqual(out.Files[:1], p.Files) || len(out.Directories) != 1 || out.Directories[0].Path != "/mnt1/usr/lib/vphone" {
		t.Fatal(out, err)
	}
	var total int64
	for i, file := range out.Files {
		total += file.Bytes
		if i >= 3 && file.Mode != 0755 {
			t.Fatal(file)
		}
	}
	if total != got.Bytes || out.Files[2].PreviousSHA256 != s.cacheHash || out.Files[2].Target != "/"+guestServiceCache || out.Files[3].SHA256 != s.executable.sum || out.Files[4].SHA256 != s.swift.sum {
		t.Fatal(got, out.Files)
	}
	read := func(name string) map[string]any {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		var cfg map[string]any
		if f, err := plist.Unmarshal(data, &cfg); err != nil || f != plist.BinaryFormat {
			t.Fatal(err)
		}
		return cfg
	}
	original := read(filepath.Join(o.Originals, guestServiceCache))
	updated := read(filepath.Join(dir, out.Files[2].Source))
	jobs := updated["LaunchDaemons"].(map[string]any)
	if len(jobs) != 2 || jobs[agentJob].(map[string]any)["Label"] != "com.vphone.vphoned" {
		t.Fatal(jobs)
	}
	delete(jobs, agentJob)
	if !reflect.DeepEqual(original, updated) {
		t.Fatal("guest metadata lost")
	}
	o.BaseManifest = o.Output
	o.Output = filepath.Join(dir, "duplicate.json")
	if _, err := s.stage(ctx, o); err == nil {
		t.Fatal("accepted duplicate targets")
	}
	write(t, filepath.Join(dir, "base"), []byte("oops"))
	o.BaseManifest = filepath.Join(dir, "base.json")
	if _, err := s.stage(ctx, o); err == nil {
		t.Fatal("accepted damaged base")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 4 {
		t.Fatal(entries, err)
	}
}

func TestStageAgentRejectsInvalidInputs(t *testing.T) {
	for _, tc := range []string{"archive", "agent", "job", "library", "cache", "missing", "cancel", "relative", "corrupt-runtime", "missing-runtime"} {
		t.Run(tc, func(t *testing.T) {
			s, o := agentFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch tc {
			case "corrupt-runtime":
				write(t, filepath.Join(o.Originals, "vphoned"), []byte("stock"))
			case "missing-runtime":
				t.Setenv("SINAPIS_IOS_GUEST_DIR", t.TempDir())
			case "archive":
				s.archive.sum = ""
			case "agent":
				s.executable.sum = ""
			case "job":
				s.job.sum = ""
			case "library":
				s.swift.sum = ""
			case "cache":
				s.cacheHash = ""
			case "missing":
				s.swift.name = "absent"
			case "cancel":
				cancel()
			case "relative":
				o.Originals = "."
			}
			if got, err := s.stage(ctx, o); err == nil || got.Manifest != "" || tc == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(got, err)
			}
			if entries, err := os.ReadDir(filepath.Dir(o.Output)); err != nil || len(entries) != 0 {
				t.Fatal(entries, err)
			}
		})
	}
}

func TestStageAgentExclusivePublish(t *testing.T) {
	s, o := agentFixture(t)
	ctx := t.Context()
	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := s.stage(ctx, o)
			done <- err
		}()
	}
	if a, b := <-done, <-done; (a == nil) == (b == nil) {
		t.Fatal(a, b)
	}
	dir := filepath.Dir(o.Output)
	p, err := readBulkManifest(dir, o.Output)
	if err != nil || len(p.Files) != 4 {
		t.Fatal(err)
	}
	if err := checkPayloadSources(ctx, dir, p, ""); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatal(entries, err)
	}
}

func TestAgentServiceCacheRejectsConflicts(t *testing.T) {
	s, o := agentFixture(t)
	job, err := s.job.readResource(o.Resources)
	if err != nil {
		t.Fatal(err)
	}
	for _, jobs := range []any{nil, map[string]any{}, map[string]any{agentJob: map[string]any{}}, map[string]any{"other": map[string]any{"Label": "com.vphone.vphoned"}}} {
		cache, err := plist.Marshal(map[string]any{"LaunchDaemons": jobs}, plist.BinaryFormat)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := agentServiceCache(cache, job); err == nil {
			t.Fatal(jobs)
		}
	}
}

func TestStageAgentRealInputs(t *testing.T) {
	o := AgentStageOptions{Resources: os.Getenv("SINAPIS_TEST_VPHONE_ZIP"), Originals: os.Getenv("SINAPIS_TEST_GUEST_ORIGINALS"), Output: filepath.Join(t.TempDir(), "agent.json")}
	if o.Resources == "" || o.Originals == "" {
		t.Skip("requires local VPhone resources and captured guest originals")
	}
	got, err := StageAgent(t.Context(), o)
	if err != nil || got.Files != 4 || got.Bytes != 12233411 {
		t.Fatal(got, err)
	}
	p, err := readBulkManifest(filepath.Dir(o.Output), o.Output)
	if err != nil || len(p.Files) != 4 || p.Files[1].SHA256 != "0561ab7f373c00776a0241be7b17bdfad3d3a126f8db5b4bbbe39b079f0bf271" {
		t.Fatal(p, err)
	}
}

func TestStageAgentSignedRuntime(t *testing.T) {
	image := os.Getenv("SINAPIS_TEST_VPHONED")
	if image == "" {
		t.Skip("requires the signed guest binary")
	}
	s, opts := agentFixture(t)
	s.executable = agent23G90().executable
	t.Setenv("SINAPIS_IOS_GUEST_DIR", filepath.Dir(image))
	got, err := s.stage(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := readBulkManifest(filepath.Dir(got.Manifest), got.Manifest)
	if err != nil || len(payload.Files) != 4 {
		t.Fatal(err)
	}
	f := payload.Files[2]
	if f.Target != agentTarget || f.Mode != 0755 || f.SHA256 != s.executable.sum || f.Bytes != s.executable.size {
		t.Fatal(f)
	}
	if err := s.executable.verify(t.Context(), filepath.Join(filepath.Dir(got.Manifest), f.Source)); err != nil {
		t.Fatal(err)
	}
}

func TestStageAgentSignedDownload(t *testing.T) {
	if os.Getenv("SINAPIS_TEST_GUEST_DOWNLOAD") != "1" {
		t.Skip("requires GitHub release access")
	}
	t.Setenv("SINAPIS_IOS_GUEST_DIR", "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	s := agent23G90()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for range 2 {
		data, err := s.runtime(ctx)
		if err != nil || int64(len(data)) != s.executable.size {
			t.Fatal(err, len(data))
		}
		if err := s.executable.write(ctx, t.TempDir(), data); err != nil {
			t.Fatal(err)
		}
	}
}
