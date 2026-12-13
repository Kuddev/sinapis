package ui

import (
	"fmt"
	"log"

	"github.com/Kuddev/mujica-ui/gfx"
)

type layoutWarning struct {
	id   gfx.ID
	node int32
	code string
}

func (f *frame) warn(n *node, index int32, code, detail string) {
	if f.page == nil || !f.page.config.Debug {
		return
	}
	p := f.page
	key := layoutWarning{id: n.id, node: index, code: code}
	if p.warnings[key] {
		return
	}
	if p.warnings == nil {
		p.warnings = make(map[layoutWarning]bool)
	}
	p.warnings[key] = true
	label := n.label
	if label == "" {
		label = n.text
	}
	message := fmt.Sprintf("mujica: %s on %q (node %d)", detail, label, index)
	if p.config.OnDiagnostic != nil {
		p.config.OnDiagnostic(message)
	} else {
		log.Print(message)
	}
}
