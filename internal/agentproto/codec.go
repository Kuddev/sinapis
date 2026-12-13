// Package agentproto implements the sinapis.agent.v1 framed protobuf transport.
package agentproto

import (
	"encoding/binary"
	"errors"
	"io"

	pb "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"google.golang.org/protobuf/proto"
)

const Protocol = "sinapis.agent.v1"
const Port uint32 = 6201
const MaxFrame = 1 << 20

// Bootstrap describes the guest listener. Credentials and host sockets
// must never be exposed through firmware configuration.
type Bootstrap struct {
	Protocol  string `json:"protocol"`
	Transport string `json:"transport"`
	Port      uint32 `json:"port"`
	CID       uint32 `json:"cid"`
}

func VSockBootstrap(cid uint32) Bootstrap {
	return Bootstrap{Protocol: Protocol, Transport: "vsock", Port: Port, CID: cid}
}

func Read(r io.Reader) (*pb.Envelope, error) {
	var size [4]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(size[:])
	if n == 0 || n > MaxFrame {
		return nil, errors.New("agent frame length outside v1 limits")
	}
	data := make([]byte, int(n))
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, err
	}
	var message pb.Envelope
	if err := proto.Unmarshal(data, &message); err != nil {
		return nil, err
	}
	if message.Message == nil {
		return nil, errors.New("agent frame has no message")
	}
	return &message, nil
}
func Write(w io.Writer, message *pb.Envelope) error {
	if message == nil || message.Message == nil {
		return errors.New("empty agent message")
	}
	data, err := proto.Marshal(message)
	if err != nil {
		return err
	}
	if len(data) == 0 || len(data) > MaxFrame {
		return errors.New("agent frame exceeds v1 limits")
	}
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(len(data)))
	for _, part := range [][]byte{size[:], data} {
		for len(part) > 0 {
			n, err := w.Write(part)
			if err != nil {
				return err
			}
			if n <= 0 || n > len(part) {
				return io.ErrShortWrite
			}
			part = part[n:]
		}
	}
	return nil
}

// ValidateVSock checks both ends of the firmware-to-guest contract. CID 0,
// the local and host CIDs, and the wildcard are never device identities.
func (b Bootstrap) ValidateVSock(cid uint32) error {
	if cid < 3 || cid == ^uint32(0) || b != VSockBootstrap(cid) {
		return errors.New("agent v1 vsock bootstrap does not match the guest CID and port")
	}
	return nil
}
