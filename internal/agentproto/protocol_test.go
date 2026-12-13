package agentproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"net"
	"testing"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
)

func TestFramingRejectsOversizeAndTruncation(t *testing.T) {
	var b bytes.Buffer
	original := &pb.Envelope{Message: &pb.Envelope_Handshake{Handshake: &pb.Handshake{AgentVersion: "1.0", Os: "ios", Capabilities: []string{"health"}}}}
	if err := Write(&b, original); err != nil {
		t.Fatal(err)
	}
	data := append([]byte(nil), b.Bytes()...)
	for i := 1; i < len(data); i++ {
		if _, err := Read(bytes.NewReader(data[:i])); err == nil {
			t.Fatal("accepted truncated frame", i)
		}
	}
	decoded, err := Read(&b)
	if err != nil || decoded.GetHandshake().Os != "ios" {
		t.Fatal(decoded, err)
	}
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], MaxFrame+1)
	if _, err := Read(bytes.NewReader(size[:])); err == nil {
		t.Fatal("accepted oversized length")
	}
}
func agentPair(t *testing.T) (*Session, net.Conn) {
	t.Helper()
	host, guest := net.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Write(guest, &pb.Envelope{Message: &pb.Envelope_Handshake{Handshake: &pb.Handshake{AgentVersion: "1.0.0", Os: "ios", Capabilities: []string{"health", "input"}}}})
	}()
	s, err := Connect(context.Background(), host, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(); guest.Close() })
	return s, guest
}
func TestCallsNotificationsCancellationAndCapabilities(t *testing.T) {
	s, guest := agentPair(t)
	if _, err := s.Call(context.Background(), "ui.snapshot", nil); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		r, err := Read(guest)
		if err != nil {
			done <- err
			return
		}
		if err = Write(guest, &pb.Envelope{Message: &pb.Envelope_Notification{Notification: &pb.Notification{Seq: 1, Type: "guest.log", Payload: []byte("hello")}}}); err != nil {
			done <- err
			return
		}
		done <- Write(guest, &pb.Envelope{Message: &pb.Envelope_Response{Response: &pb.Response{Id: r.GetRequest().Id, Payload: []byte("ok")}}})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	value, err := s.Call(ctx, "health", nil)
	if err != nil || string(value) != "ok" {
		t.Fatal(string(value), err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case n := <-s.Notifications():
		if string(n.Payload) != "hello" {
			t.Fatal(n)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	short, stop := context.WithTimeout(ctx, 15*time.Millisecond)
	defer stop()
	if _, err = s.Call(short, "health", nil); err == nil {
		t.Fatal("cancelled blocked write succeeded")
	}
	select {
	case <-s.Done():
	case <-ctx.Done():
		t.Fatal("session leaked after cancellation")
	}
}
func TestUnsolicitedResponseClosesSession(t *testing.T) {
	s, guest := agentPair(t)
	go Write(guest, &pb.Envelope{Message: &pb.Envelope_Response{Response: &pb.Response{Id: 999}}})
	select {
	case <-s.Done():
		if s.Err() == nil {
			t.Fatal("missing protocol error")
		}
	case <-time.After(time.Second):
		t.Fatal("unsolicited reply ignored")
	}
}
func TestNormalizedInputValidation(t *testing.T) {
	event := &pb.InputEvent{Sequence: 1, Event: &pb.InputEvent_Touch{Touch: &pb.Touch{Id: 9, Phase: pb.Touch_BEGIN, X: .5, Y: 1, Pressure: 1}}}
	if err := ValidateInput(event); err != nil {
		t.Fatal(err)
	}
	for _, x := range []float64{-1, 1.001, math.NaN(), math.Inf(1)} {
		event.GetTouch().X = x
		if err := ValidateInput(event); err == nil {
			t.Fatal("invalid coordinate accepted", x)
		}
	}
	event.Event = &pb.InputEvent_Text{Text: &pb.Text{Utf8: "中文输入"}}
	if err := ValidateInput(event); err != nil {
		t.Fatal(err)
	}
	event.GetText().Utf8 = string([]byte{0xff})
	if err := ValidateInput(event); err == nil {
		t.Fatal("invalid UTF-8 accepted")
	}
}
