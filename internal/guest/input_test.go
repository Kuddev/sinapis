package guest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTypeTextCommitsUTF8WithoutChangingCharacters(t *testing.T) {
	want := "中文输入法 Shift + ! @ #"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Method string            `json:"method"`
			Params map[string]string `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if request.Method != "input.type" || request.Params["text"] != want {
			t.Errorf("request = %+v", request)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "result": map[string]bool{"accepted": true}})
	}))
	defer server.Close()
	client, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.TypeText(context.Background(), want); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", string([]byte{0xff}), string(make([]byte, 64<<10+1))} {
		if err := client.TypeText(context.Background(), invalid); err == nil {
			t.Fatal("invalid text input accepted")
		}
	}
}
