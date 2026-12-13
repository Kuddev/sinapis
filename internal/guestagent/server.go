// Package guestagent serves the frozen agent v1 protocol inside a guest.
package guestagent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	pb "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/agentproto"
	"github.com/Kuddev/sinapis/internal/guest"
)

type Hooks struct {
	Version    func(context.Context) (guest.SystemVersion, error)
	Resolution func(context.Context) (guest.Resolution, error)
	Screenshot func(context.Context, int) (guest.Screenshot, error)
	Launch     func(context.Context, string) (int64, error)
	Shutdown   func(context.Context) error
}

type Server struct {
	OS       string
	Exchange string
	Hooks    Hooks
	// Token is required on loopback HTTP. Native vsock authenticates the host CID.
	Token string
}

const protocol = agentproto.Protocol

func (s Server) hello() *pb.Handshake {
	caps := []string{"health", "health.detail"}
	if s.Exchange != "" {
		caps = append(caps, "files.read", "files.write")
	}
	if s.Hooks.Version != nil {
		caps = append(caps, "system.version")
	}
	if s.Hooks.Resolution != nil {
		caps = append(caps, "display.info")
	}
	if s.Hooks.Screenshot != nil {
		caps = append(caps, "display.screenshot")
	}
	if s.Hooks.Launch != nil {
		caps = append(caps, "apps.launch")
	}
	if s.Hooks.Shutdown != nil {
		caps = append(caps, "system.shutdown")
	}
	return &pb.Handshake{Os: s.OS, AgentVersion: "1.0", Capabilities: caps}
}

func validToken(token string) bool {
	return token != "" && len(token) <= 4096 && strings.IndexFunc(token, func(r rune) bool { return r < 33 || r > 126 }) < 0
}

// Serve owns l. TCP listeners must be loopback-only. Every accepted stream
// has its own transfer table and all handlers are joined on cancellation.
func (s Server) Serve(ctx context.Context, l net.Listener) error {
	defer l.Close()
	tcp, web := l.Addr().(*net.TCPAddr)
	if web && (!tcp.IP.IsLoopback() || !validToken(s.Token)) || !web && l.Addr().Network() != "vsock" {
		return errors.New("expected a host-only vsock or authenticated loopback listener")
	}
	if s.OS != "macos" && s.OS != "linux" {
		return errors.New("invalid guest OS")
	}
	var root *os.Root
	if s.Exchange != "" {
		var err error
		root, err = os.OpenRoot(s.Exchange)
		if err != nil {
			return err
		}
		defer root.Close()
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() { l.Close() })
	var wg sync.WaitGroup
	defer func() { stop(); cancel(); wg.Wait() }()
	slots := make(chan struct{}, 8)
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			s.serve(ctx, conn, root, web)
		}()
	}
}

func upgrade(c net.Conn, token string) (io.Reader, error) {
	peer, ok := c.RemoteAddr().(*net.TCPAddr)
	if !ok || !peer.IP.IsLoopback() || !validToken(token) {
		return nil, errors.New("invalid loopback transport")
	}
	limit := &io.LimitedReader{R: c, N: 16 << 10}
	br := bufio.NewReader(limit)
	req, err := http.ReadRequest(br)
	if err != nil {
		return nil, err
	}
	if len(req.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(req.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
		io.WriteString(c, "HTTP/1.1 401 Unauthorized\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return nil, errors.New("unauthorized")
	}
	if req.Method != "GET" || req.RequestURI != "/v1/agent" || req.Proto != "HTTP/1.1" || req.ContentLength != 0 || len(req.TransferEncoding) != 0 || !strings.EqualFold(req.Header.Get("Connection"), "Upgrade") || req.Header.Get("Upgrade") != protocol {
		return nil, errors.New("bad upgrade")
	}
	limit.N = 1<<63 - 1
	_, err = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+protocol+"\r\n\r\n")
	return br, err
}

func (s Server) serve(ctx context.Context, c net.Conn, root *os.Root, web bool) {
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if c.SetDeadline(time.Now().Add(10*time.Second)) != nil {
		return
	}
	var reader io.Reader = c
	token := ""
	if web {
		var err error
		token = s.Token
		reader, err = upgrade(c, token)
		if err != nil {
			return
		}
	}
	if agentproto.Write(c, &pb.Envelope{Message: &pb.Envelope_Handshake{Handshake: s.hello()}}) != nil {
		return
	}
	sess := session{root: root, hooks: s.Hooks, transfers: make(map[string]*transfer)}
	defer sess.close()
	for {
		if c.SetReadDeadline(time.Now().Add(60*time.Second)) != nil {
			return
		}
		msg, err := agentproto.Read(reader)
		if err != nil {
			return
		}
		r := msg.GetRequest()
		if r == nil || r.Id == 0 || subtle.ConstantTimeCompare([]byte(r.Token), []byte(token)) != 1 {
			return
		}
		op, done := context.WithTimeout(ctx, operationTimeout(r.Method))
		data, err := sess.call(op, r.Method, r.Payload)
		if op.Err() != nil {
			err = op.Err()
		}
		done()
		reply := &pb.Response{Id: r.Id, Payload: data}
		if err != nil {
			reply.Payload = nil
			reply.Error = responseCode(r.Method, err)
		}
		if c.SetWriteDeadline(time.Now().Add(15*time.Second)) != nil || agentproto.Write(c, &pb.Envelope{Message: &pb.Envelope_Response{Response: reply}}) != nil {
			return
		}
	}
}

func decode(data []byte, v any) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return utf8.Valid(data) && d.Decode(v) == nil && d.Decode(&struct{}{}) == io.EOF
}

var invalid = errors.New("invalid agent request")

func (s *session) call(ctx context.Context, method string, data []byte) ([]byte, error) {
	s.expire()
	switch method {
	case "health":
		if len(data) == 0 {
			return []byte("ok"), nil
		}
	case "health.detail":
		if len(data) == 0 {
			status := map[string]any{"ready": true, "protocol": protocol, "exchange": s.root != nil, "desktop": false}
			if s.hooks.Resolution != nil {
				res, err := s.hooks.Resolution(ctx)
				if err == nil && validResolution(res) {
					status["desktop"] = true
					status["resolution"] = res
				} else {
					status["desktop_error"] = "display_unavailable"
				}
			}
			return json.Marshal(status)
		}
	case "system.version":
		if len(data) == 0 && s.hooks.Version != nil {
			v, err := s.hooks.Version(ctx)
			if err != nil {
				return nil, err
			}
			return json.Marshal(v)
		}
	case "system.shutdown":
		if len(data) == 0 && s.hooks.Shutdown != nil {
			return []byte("ok"), s.hooks.Shutdown(ctx)
		}
	case "display.info":
		if len(data) == 0 && s.hooks.Resolution != nil {
			v, err := s.hooks.Resolution(ctx)
			if err != nil {
				return nil, err
			}
			if !validResolution(v) {
				return nil, errors.New("invalid desktop dimensions")
			}
			return json.Marshal(v)
		}
	case "display.screenshot":
		var req struct {
			Limit int `json:"max_dimension"`
		}
		if s.hooks.Screenshot != nil && decode(data, &req) && req.Limit >= 1 && req.Limit <= 4096 {
			shot, err := s.hooks.Screenshot(ctx, req.Limit)
			if err != nil {
				return nil, err
			}
			return s.capture(shot, req.Limit)
		}
	case "apps.launch":
		var req struct {
			ID string `json:"id"`
		}
		if s.hooks.Launch != nil && decode(data, &req) && ValidAppID(req.ID) {
			pid, err := s.hooks.Launch(ctx, req.ID)
			if err != nil {
				return nil, err
			}
			if pid <= 0 {
				return nil, errors.New("application did not start")
			}
			return json.Marshal(map[string]int64{"pid": pid})
		}
	case "files.write", "files.read":
		if s.root != nil {
			return s.block(ctx, method == "files.write", data)
		}
	}
	return nil, invalid
}

func ValidAppID(id string) bool {
	if id == "" || len(id) > 256 || id[0] == '-' || id[0] == '.' || strings.Contains(id, "..") {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}
