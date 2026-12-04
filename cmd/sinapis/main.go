package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"

	"github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	desktop "github.com/Kuddev/sinapis/internal/app"
	"github.com/Kuddev/sinapis/internal/cli"
	"github.com/Kuddev/sinapis/internal/control"
	"github.com/Kuddev/sinapis/internal/runtimeui"
	"github.com/Kuddev/sinapis/internal/service"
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
	switch runtime.GOOS {
	case "linux":
		app.SetInterfaceFontFamily("Noto Sans, Noto Sans CJK SC")
	case "windows":
		app.SetInterfaceFontFamily("Segoe UI Variable")
	case "darwin":
		app.SetInterfaceFontFamily("")
	}
	backend := service.New("")
	backend.Runtime = runtimeui.New(control.Options{}, "", "")
	m := desktop.New(backend)
	defer m.Close()
	var canvas gfx.Canvas
	config := m.Config()
	if err := app.RunCanvas(config, &canvas); err != nil {
		log.Fatal(err)
	}
}
