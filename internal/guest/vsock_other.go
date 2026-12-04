//go:build !linux

package guest

import (
	"context"
	"errors"
	"net"
)

func dialVSock(context.Context, uint32, uint32) (net.Conn, error) {
	return nil, errors.New("当前平台没有直接 AF_VSOCK 适配；请在 Linux / WSL 中运行 CLI，或配置显式的回环 HTTP 转发")
}
