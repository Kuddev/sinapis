package guest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTypeTextReceipts(t *testing.T) {
	for _, tc := range []struct {
		name, text, result string
		ok                 bool
	}{
		{"explicit", "a", `{"accepted":true}`, true},
		{"ascii", "fast", `{"method":"unicode_hid","sent":4}`, true},
		{"unicode", "芥子e\u0301👩🏽‍💻🇨🇳\r\n", `{"method":"unicode_hid","sent":6}`, true},
		{"code points", "e\u0301", `{"method":"unicode_hid","sent":2}`, false},
		{"partial", "输入", `{"method":"unicode_hid","sent":1}`, false},
		{"too many", "a", `{"method":"unicode_hid","sent":2}`, false},
		{"missing method", "a", `{"sent":1}`, false},
		{"unknown method", "a", `{"method":"other","sent":1}`, false},
		{"missing count", "a", `{"method":"unicode_hid"}`, false},
		{"invalid count", "a", `{"method":"unicode_hid","sent":"1"}`, false},
		{"rejected", "a", `{"accepted":false,"method":"unicode_hid","sent":1}`, false},
		{"null acceptance", "a", `{"accepted":null,"method":"unicode_hid","sent":1}`, false},
		{"conflicting count", "a", `{"accepted":true,"method":"unicode_hid","sent":0}`, false},
		{"empty", "a", `{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "result": json.RawMessage(tc.result)})
			}))
			defer server.Close()
			client, err := New(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if err := client.TypeText(t.Context(), tc.text); (err == nil) != tc.ok {
				t.Fatalf("unexpected acknowledgement for %s: %v", tc.result, err)
			}
		})
	}
}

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
