package agentproto

import (
	"context"
	"encoding/json"
	"fmt"

	pb "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
)

// Device is the common host-facing protocol used by native and legacy agents.
type Device interface {
	Handshake() *pb.Handshake
	Call(context.Context, string, []byte) ([]byte, error)
}

// Vphoned maps only the implemented legacy operations; it never advertises
// semantic UI trees or input injection that vphoned has not negotiated.
type Vphoned struct {
	Client interface {
		Health(context.Context) (json.RawMessage, error)
		RPC(context.Context, string, any) (json.RawMessage, error)
	}
}

func (Vphoned) Handshake() *pb.Handshake {
	return &pb.Handshake{AgentVersion: "1.0-compat", Os: "ios", Capabilities: []string{"health", "system.shutdown", "apps.list", "apps.install", "apps.launch"}}
}
func (v Vphoned) Call(ctx context.Context, method string, payload []byte) ([]byte, error) {
	if method == "health" {
		return v.Client.Health(ctx)
	}
	switch method {
	case "system.shutdown", "apps.list", "apps.install", "apps.launch":
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupported, method)
	}
	if len(payload) > MaxFrame-4096 || !json.Valid(payload) {
		return nil, fmt.Errorf("invalid legacy request payload")
	}
	result, err := v.Client.RPC(ctx, method, json.RawMessage(payload))
	return result, err
}

var _ Device = (*Session)(nil)
var _ Device = Vphoned{}
