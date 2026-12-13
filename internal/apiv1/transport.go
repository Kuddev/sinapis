package apiv1

import (
	"context"
	"errors"
	"net"

	"google.golang.org/grpc/credentials"
)

// The listener's filesystem permissions or pipe DACL establish the local OS
// user boundary. These credentials refuse TCP, including loopback TCP.
type localCredentials struct{}
type localIdentity struct{ credentials.CommonAuthInfo }

func (localIdentity) AuthType() string { return "sinapis-local-user" }
func localHandshake(c net.Conn) (net.Conn, credentials.AuthInfo, error) {
	switch c.LocalAddr().Network() {
	case "unix", "pipe":
		return c, localIdentity{credentials.CommonAuthInfo{SecurityLevel: credentials.PrivacyAndIntegrity}}, nil
	}
	return nil, nil, errors.New("sinapis local credentials require a Unix socket or named pipe")
}
func (localCredentials) ServerHandshake(c net.Conn) (net.Conn, credentials.AuthInfo, error) {
	return localHandshake(c)
}
func (localCredentials) ClientHandshake(ctx context.Context, _ string, c net.Conn) (net.Conn, credentials.AuthInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return localHandshake(c)
}
func (localCredentials) Info() credentials.ProtocolInfo {
	return credentials.ProtocolInfo{SecurityProtocol: "sinapis-local-user", SecurityVersion: "1"}
}
func (localCredentials) Clone() credentials.TransportCredentials { return localCredentials{} }
func (localCredentials) OverrideServerName(string) error         { return nil }
