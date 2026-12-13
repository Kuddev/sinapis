// Command sinapis-agent runs inside a macOS or Linux guest.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/Kuddev/sinapis/internal/agentproto"
	"github.com/Kuddev/sinapis/internal/guestagent"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	cid := flag.Uint64("vsock-cid", 0, "guest CID from launchd firmware binding")
	port := flag.Uint64("vsock-port", 0, "agent v1 port from launchd firmware binding")
	httpAddr := flag.String("http", "", "loopback IP:port instead of vsock 6201 (requires SINAPIS_AGENT_TOKEN)")
	exchange := flag.String("exchange", "", "private exchange directory (default ~/SinapisExchange)")
	shutdown := flag.Bool("allow-shutdown", false, "allow an authenticated host to request a normal guest shutdown")
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	bound := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "vsock-cid" || f.Name == "vsock-port" {
			bound = true
		}
	})
	var boot agentproto.Bootstrap
	if bound {
		var err error
		boot, err = boundAgent(*cid, *port, *httpAddr)
		if err != nil {
			return err
		}
	}
	token := os.Getenv("SINAPIS_AGENT_TOKEN")
	os.Unsetenv("SINAPIS_AGENT_TOKEN")
	s, err := platform(*shutdown)
	if err != nil {
		return err
	}
	if *exchange == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		*exchange = filepath.Join(home, "SinapisExchange")
	}
	if err = os.MkdirAll(*exchange, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(*exchange)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return errors.New("exchange must be a private directory (0700)")
	}
	s.Exchange = *exchange
	var l net.Listener
	if bound {
		l, err = guestagent.ListenBoundVSock(boot)
	} else if *httpAddr == "" {
		l, err = guestagent.ListenVSock()
	} else {
		host, _, e := net.SplitHostPort(*httpAddr)
		if e != nil || !net.ParseIP(host).IsLoopback() || token == "" {
			return errors.New("HTTP requires a loopback IP and SINAPIS_AGENT_TOKEN")
		}
		s.Token = token
		l, err = net.Listen("tcp", *httpAddr)
	}
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return s.Serve(ctx, l)
}

func boundAgent(cid, port uint64, httpAddr string) (agentproto.Bootstrap, error) {
	if httpAddr != "" || cid >= 1<<32 || port != uint64(agentproto.Port) {
		return agentproto.Bootstrap{}, errors.New("expected an exclusive firmware vsock CID and agent v1 port")
	}
	b := agentproto.VSockBootstrap(uint32(cid))
	return b, b.ValidateVSock(uint32(cid))
}
