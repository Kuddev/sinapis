package guest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBackupDisplayScaleCacheRenamesAndIsIdempotentWhenMissing(t *testing.T) {
	missing := false
	var gotFrom, gotTo string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params map[string]string `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Method != "files.rename" {
			t.Fatalf("unexpected RPC method: %s", req.Method)
		}
		gotFrom, gotTo = req.Params["from"], req.Params["to"]
		w.Header().Set("Content-Type", "application/json")
		if missing {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"id":1,"type":"response","error":{"code":"operation_failed","message":"No such file or directory"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":1,"type":"response","result":{"source":"` + gotFrom + `","destination":"` + gotTo + `"}}`))
	}))
	defer server.Close()

	client, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	backup, err := client.BackupDisplayScaleCache(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gotFrom != MobileGestaltCachePath || !strings.HasPrefix(backup, MobileGestaltCachePath+".bak-") || backup != gotTo {
		t.Fatalf("unexpected rename from=%q to=%q backup=%q", gotFrom, gotTo, backup)
	}

	missing = true
	backup, err = client.BackupDisplayScaleCache(context.Background())
	if err != nil || backup != "" {
		t.Fatalf("expected missing cache to be a no-op, got backup=%q err=%v", backup, err)
	}
}
