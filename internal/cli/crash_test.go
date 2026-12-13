package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCrashRoutes(t *testing.T) {
	const content = `{"bug_type":298,"incident_id":"private-id","processes":[{"name":"App","reason":"per-process-limit"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"path": "/test.ips", "encoding": "utf-8", "content": content, "bytes": len(content), "truncated": false}})
	}))
	defer srv.Close()
	local := filepath.Join(t.TempDir(), "test.ips")
	if err := os.WriteFile(local, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		var b bytes.Buffer
		err := Run(t.Context(), append([]string{"ios", "crash"}, args...), &b, io.Discard)
		return b.String(), err
	}
	for i, args := range [][]string{{"--endpoint", srv.URL, "/test.ips"}, {"--summary", "--endpoint", srv.URL, "/test.ips"}, {"--file", local}} {
		out, err := run(args...)
		if err != nil || !strings.Contains(out, "jetsam_oom") || strings.Contains(out, "private-id") != (i == 0) || strings.Contains(out, "diagnosis") != (i == 0) {
			t.Fatal(out, err)
		}
	}
	for _, args := range [][]string{{"--file", local, "/path"}, {"--file", local, "--endpoint", srv.URL}, {"--vm", "a", "--endpoint", srv.URL, "/path"}, {"--file", filepath.Dir(local)}, {"--vm", "", "/path"}} {
		if out, err := run(args...); err == nil || out != "" {
			t.Fatal(args, out, err)
		}
	}
	root, id := startDiskDaemon(t, t.TempDir(), t.TempDir())
	if out, err := run("--vm", id, "--data-dir", root, "--no-start", "/test.ips"); err == nil || !strings.Contains(err.Error(), "客体尚未就绪") {
		t.Fatal(out, err)
	}
}
