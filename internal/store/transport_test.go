package store

import (
	"errors"
	"net"
	"testing"
	"time"
)

func TestDownloadConnectionTimesOutWhenPeerStopsSending(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	conn := &activityConn{Conn: client, idle: 20 * time.Millisecond}
	_, err := conn.Read(make([]byte, 1))
	var networkErr net.Error
	if !errors.As(err, &networkErr) || !networkErr.Timeout() {
		t.Fatalf("idle read did not time out: %v", err)
	}
}
