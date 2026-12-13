package guest

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGuestCrashDiagnosis(t *testing.T) {
	const data = "Termination Reason: Code Signature Invalid"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Method string
			ID     uint64
			Params struct{ Path string }
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil || q.Method != "logs.crash" {
			t.Error(err)
		}
		m := map[string]any{"path": q.Params.Path, "content": data, "bytes": len(data), "encoding": "utf-8", "truncated": false}
		switch q.Params.Path {
		case "/encoded.ips":
			m["encoding"] = "base64"
			m["content"] = base64.StdEncoding.EncodeToString([]byte(data))
		case "/short.ips":
			m["truncated"] = true
		case "/wrong.ips":
			m["path"] = "/different.ips"
		case "/bytes.ips":
			m["bytes"] = 0
		case "/bad.ips":
			m["encoding"] = "base64"
		case "/unknown.ips":
			m["encoding"] = "raw"
		}
		json.NewEncoder(w).Encode(map[string]any{"id": q.ID, "result": m})
	}))
	defer srv.Close()
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, file := range []string{"text", "encoded", "short"} {
		v, err := c.DiagnoseCrash(t.Context(), "/"+file+".ips")
		if err != nil || len(v.Report) == 0 || v.Diagnosis.Truncated != (file == "short") || (v.Diagnosis.Cause == "code_signature") != (file != "short") {
			t.Fatal(file, err, v.Diagnosis)
		}
	}
	for _, file := range []string{"wrong", "bytes", "bad", "unknown", "../text"} {
		if _, err := c.DiagnoseCrash(t.Context(), "/"+file+".ips"); err == nil {
			t.Fatal(file)
		}
	}
}
