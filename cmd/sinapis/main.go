package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"

	"github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/sinapis/internal/cli"
	"github.com/Kuddev/sinapis/internal/desktop"
)

func main() {
	if len(os.Args) > 1 {
		prepareConsole()
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
		defer cancel()
		if err := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "sinapis:", err)
			os.Exit(1)
		}
		return
	}
	m := desktop.New()
	defer m.Close()
	var canvas gfx.Canvas
	if err := app.RunCanvas(m.Config(), &canvas); err != nil {
		log.Fatal(err)
	}
}
