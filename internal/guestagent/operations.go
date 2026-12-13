package guestagent

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/Kuddev/sinapis/internal/agentproto"
	"github.com/Kuddev/sinapis/internal/guest"
)

// ListenBoundVSock must never fall back to a wildcard on CID mismatch.
func ListenBoundVSock(b agentproto.Bootstrap) (net.Listener, error) {
	if err := b.ValidateVSock(b.CID); err != nil {
		return nil, err
	}
	return listenVSock(b.CID)
}

func validResolution(v guest.Resolution) bool {
	return v.Width > 0 && v.Height > 0 && max(v.Width, v.Height) <= 65536 && v.PixelsPerPoint >= 0 && v.PixelsPerPoint <= 16
}

func operationTimeout(method string) time.Duration {
	switch method {
	case "health", "health.detail", "display.info", "system.version":
		return 5 * time.Second
	case "apps.launch", "display.screenshot":
		return 15 * time.Second
	default:
		return 30 * time.Second
	}
}

// The v1 string error field carries stable codes only. Never expose guest
// paths, subprocess output, environment variables or private exchange names.
func responseCode(method string, err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, invalid):
		return "invalid_request"
	}
	switch method {
	case "display.info":
		return "display_unavailable"
	case "display.screenshot":
		return "capture_failed"
	case "apps.launch":
		return "launch_failed"
	case "files.read", "files.write":
		return "transfer_failed"
	case "system.shutdown":
		return "shutdown_failed"
	default:
		return "agent_unavailable"
	}
}
