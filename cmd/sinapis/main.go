package main

import (
	"log"

	"github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/sinapis/internal/desktop"
)

func main() {
	m := desktop.New()
	defer m.Close()
	var canvas gfx.Canvas
	if err := app.RunCanvas(m.Config(), &canvas); err != nil {
		log.Fatal(err)
	}
}
