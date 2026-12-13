package guest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/agentproto"
)

func sendHello(w io.Writer, capabilities ...string) error {
	h := &pb.Handshake{Os: "linux", AgentVersion: "1.3", Capabilities: capabilities}
	return agentproto.Write(w, &pb.Envelope{Message: &pb.Envelope_Handshake{Handshake: h}})
}

func replyToAgent(w io.Writer, id uint64, data []byte) error {
	return agentproto.Write(w, &pb.Envelope{Message: &pb.Envelope_Response{Response: &pb.Response{Id: id, Payload: data}}})
}

func TestAgentHTTPUpgrade(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	serve := func(w http.ResponseWriter, r *http.Request) error {
		if r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("Upgrade") != "sinapis.agent.v1" || r.URL.Path != "/v1/agent" {
			return errors.New("bad upgrade")
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return err
		}
		defer conn.Close()
		fmt.Fprint(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: sinapis.agent.v1\r\n\r\n")
		if err := sendHello(rw, "health", "system.version", "display.info", "apps.launch", "system.shutdown"); err != nil {
			return err
		}
		if err := rw.Flush(); err != nil {
			return err
		}
		for _, call := range []struct{ method, in, out string }{
			{"health", "", "ok"}, {"system.version", "", `{"version":"6.1"}`}, {"display.info", "", `{"width":1920,"height":1080}`},
			{"apps.launch", `{"id":"org.example.Editor"}`, `{"pid":99}`}, {"system.shutdown", "", ""},
		} {
			env, err := agentproto.Read(rw)
			if err != nil {
				return err
			}
			q := env.GetRequest()
			if q == nil || q.Token != "test-token" || q.Method != call.method || string(q.Payload) != call.in {
				return fmt.Errorf("invalid %s request", call.method)
			}
			if err := replyToAgent(conn, q.Id, []byte(call.out)); err != nil {
				return err
			}
		}
		return nil
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { done <- serve(w, r) }))
	defer srv.Close()
	c, err := DialAgent(ctx, srv.URL, "linux", "test-token")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Health(ctx); err != nil {
		t.Fatal(err)
	}
	if v, err := c.Version(ctx); err != nil || v.Version != "6.1" || c.Handshake().AgentVersion != "1.3" {
		t.Fatal(v, err)
	}
	if r, err := c.Resolution(ctx); err != nil || r != (Resolution{Width: 1920, Height: 1080}) {
		t.Fatal(r, err)
	}
	if pid, err := c.LaunchApp(ctx, "org.example.Editor"); err != nil || pid != 99 {
		t.Fatal(pid, err)
	}
	if err := c.Upload(ctx, "sample", bytes.NewReader(nil), 0); !errors.Is(err, agentproto.ErrUnsupported) {
		t.Fatal(err)
	}
	if err := c.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAgentEndpointPolicy(t *testing.T) {
	ep, err := parseEndpoint("vsock://7:6201")
	if err != nil || ep.cid != 7 || ep.port != agentproto.Port {
		t.Fatal(ep, err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/agent" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("redirect or invalid token sent")
		}
		http.Redirect(w, r, "/redirect", 302)
	}))
	defer srv.Close()
	for _, tc := range [][2]string{{"http://192.0.2.1:6201", "test"}, {srv.URL, ""}, {srv.URL, "t\nx"}, {srv.URL, "test"}} {
		if c, err := DialAgent(t.Context(), tc[0], "linux", tc[1]); err == nil {
			c.Close()
			t.Fatal("accepted endpoint")
		}
	}
}

func fileAgent(t *testing.T, reply func(string, fileBlock) fileReply) *AgentClient {
	t.Helper()
	host, remote := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer remote.Close()
		if err := sendHello(remote, "files.read", "files.write"); err != nil {
			t.Error(err)
			return
		}
		for {
			e, err := agentproto.Read(remote)
			if err != nil {
				return
			}
			req := e.GetRequest()
			var b fileBlock
			if req == nil || json.Unmarshal(req.Payload, &b) != nil || b.Transfer == "" || b.Path != "dir/data" {
				t.Error("invalid block")
				return
			}
			data, _ := json.Marshal(reply(req.Method, b))
			if err := replyToAgent(remote, req.Id, data); err != nil {
				return
			}
		}
	}()
	client, err := ConnectAgent(t.Context(), host, "linux", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close(); <-done })
	return client
}

func TestAgentFileTransfer(t *testing.T) {
	for _, size := range []int{0, agentBlockSize, agentBlockSize + 13} {
		data := bytes.Repeat([]byte{123}, size)
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		var stored bytes.Buffer
		ids := map[string]string{}
		c := fileAgent(t, func(method string, b fileBlock) fileReply {
			if id := ids[method]; id != "" && b.Transfer != id {
				t.Error("transfer changed")
			}
			ids[method] = b.Transfer
			off := b.Offset
			if method == "files.write" {
				if off != int64(stored.Len()) || len(b.Data) > agentBlockSize {
					t.Error("bad upload")
				}
				stored.Write(b.Data)
				off += int64(len(b.Data))
				if len(b.Data) == 0 && (b.SHA256 != sum || !bytes.Equal(stored.Bytes(), data)) {
					t.Error("bad digest")
				}
				return fileReply{Offset: &off, SHA256: b.SHA256}
			}
			if off == int64(size) {
				return fileReply{Offset: &off, SHA256: sum}
			}
			return fileReply{Offset: &off, Data: stored.Bytes()[off:min(off+agentBlockSize, int64(size))]}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		if err := c.Upload(ctx, "dir/data", bytes.NewReader(data), int64(size)); err != nil {
			t.Fatal(err)
		}
		var got bytes.Buffer
		if err := c.Download(ctx, "dir/data", &got, int64(size)); err != nil || !bytes.Equal(got.Bytes(), data) {
			t.Fatal(size, got.Len(), err)
		}
		cancel()
	}
}

func TestAgentRejectsInvalidTransfer(t *testing.T) {
	zero, one := int64(0), int64(1)
	for _, bad := range []fileReply{{}, {Offset: &one}, {Offset: &zero}, {Offset: &zero, SHA256: "bad"}, {Offset: &zero, Data: []byte("xx")}} {
		c := fileAgent(t, func(string, fileBlock) fileReply { return bad })
		if err := c.Download(t.Context(), "dir/data", io.Discard, 1); err == nil {
			t.Fatal(bad)
		}
		if err := c.Upload(t.Context(), "dir/data", bytes.NewReader(nil), 0); err == nil {
			t.Fatal(bad)
		}
	}
	c := fileAgent(t, func(string, fileBlock) fileReply { t.Error("unexpected call"); return fileReply{} })
	for _, path := range []string{".", "../x", "/x", "C:\\x", "x/../y"} {
		if err := c.Download(t.Context(), path, io.Discard, 10); err == nil {
			t.Fatal(path)
		}
	}
	if err := c.Upload(t.Context(), "dir/data", bytes.NewReader(nil), 1); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.Download(ctx, "dir/data", io.Discard, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
