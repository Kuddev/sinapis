package guest

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Kuddev/sinapis/internal/agentproto"
)

func TestAgentCaptureValidation(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"ok", "truncated", "dimensions", "path"} {
		c, r := net.Pipe()
		done := make(chan error, 1)
		go func() {
			defer r.Close()
			if err := sendHello(r, "display.screenshot"); err != nil {
				done <- err
				return
			}
			msg, err := agentproto.Read(r)
			if err != nil {
				done <- err
				return
			}
			shot := struct {
				Screenshot
				Path string `json:"path,omitempty"`
			}{Screenshot: Screenshot{"image/png", 4, 3, buf.Len(), buf.Bytes()}}
			switch mode {
			case "truncated":
				shot.Data = shot.Data[:shot.Bytes-8]
				shot.Bytes -= 8
			case "dimensions":
				shot.Width = 1
			case "path":
				shot.Path = "../other"
				shot.Data = nil
			}
			body, _ := json.Marshal(shot)
			done <- replyToAgent(r, msg.GetRequest().Id, body)
		}()
		client, err := ConnectAgent(t.Context(), c, "linux", "")
		if err != nil {
			t.Fatal(err)
		}
		shot, err := client.Screenshot(t.Context(), 10)
		client.Close()
		if e := <-done; e != nil {
			t.Fatal(e)
		}
		if (mode == "ok") != (err == nil) || err == nil && !bytes.Equal(buf.Bytes(), shot.Data) {
			t.Fatal(mode, err)
		}
	}
}
func TestVphonedControl(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/v1/rpc" {
			w.Write([]byte(`{"result":{"ios_version":"26","screen":{"width":393,"height":852}}}`))
			return
		}
		if r.URL.Query().Get("path") != legacyExchange+"hello" {
			t.Error("invalid guest file")
		}
		w.Write([]byte("hello"))
	}))
	defer s.Close()
	c, err := New(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	v := VphonedControl{c}
	if got, err := v.Version(t.Context()); err != nil || got.Version != "26" {
		t.Fatal(got, err)
	}
	if got, err := v.Resolution(t.Context()); err != nil || got.Height != 852 {
		t.Fatal(got, err)
	}
	var buf bytes.Buffer
	if err := v.Download(t.Context(), "hello", &buf, 5); err != nil || buf.String() != "hello" {
		t.Fatal(buf.String(), err)
	}
	if v.Download(t.Context(), "hello", &buf, 4) == nil || v.Download(t.Context(), "../hello", &buf, 5) == nil {
		t.Fatal("invalid download accepted")
	}
}
