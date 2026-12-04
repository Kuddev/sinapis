package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
)

func loopbackListener(address string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, errors.New("bridge 只允许绑定回环 IP，例如 127.0.0.1:1339")
	}
	return net.Listen("tcp", address)
}

func runBridge(ctx context.Context, args []string, out, errOut io.Writer) error {
	flags := flag.NewFlagSet("ios bridge", flag.ContinueOnError)
	flags.SetOutput(errOut)
	endpoint := flags.String("endpoint", "vsock://3:1339", "WSL / Linux 内可达的 vphoned 地址")
	address := flags.String("listen", "127.0.0.1:1339", "只允许回环 IP")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("bridge 不接受位置参数")
	}
	client, err := guest.New(*endpoint)
	if err != nil {
		return err
	}
	defer client.Close()
	listener, err := loopbackListener(*address)
	if err != nil {
		return err
	}
	defer listener.Close()
	server := &http.Server{Handler: client.BridgeHandler(), ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout: 30 * time.Second, WriteTimeout: 10 * time.Minute, MaxHeaderBytes: 64 << 10}
	if err := encode(out, map[string]string{"listen": listener.Addr().String(), "target": *endpoint}); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			server.Close()
			return fmt.Errorf("关闭 bridge：%w", err)
		}
		<-done
		return nil
	}
}
