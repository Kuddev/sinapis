package store

import (
	"context"
	"net"
	"time"
)

// Downloads may take hours, but a dead peer must not hold a worker forever.
// The deadline is refreshed on actual I/O, so a progressing transfer has no
// wall-clock limit beyond its caller's context.
func dialDownload(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := (&net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	return &activityConn{Conn: conn, idle: 60 * time.Second}, nil
}

type activityConn struct {
	net.Conn
	idle time.Duration
}

func (c *activityConn) Read(p []byte) (int, error) {
	if err := c.Conn.SetReadDeadline(time.Now().Add(c.idle)); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

func (c *activityConn) Write(p []byte) (int, error) {
	if err := c.Conn.SetWriteDeadline(time.Now().Add(c.idle)); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}
