//go:build darwin

package darwin

/*
#include <stdlib.h>
#include "status_item_darwin.h"
*/
import "C"

import "github.com/Kuddev/mujica-ui/internal/platform"

// dockIconPixels is the size the Dock icon is made at: 256 points on a 2x screen.
const dockIconPixels = 512

// setApplicationIcon puts the icon in the Dock for a program that is not in an
// .app bundle; a bundle keeps its own.
func setApplicationIcon(icon platform.WindowIcon) {
	if !icon.Valid() {
		return
	}
	// Every Dock icon has a margin around its tile; a full-bleed picture gets one.
	tile := icon.Tile(dockIconPixels, platform.MacInset)
	pixels := C.CBytes(tile.RGBA)
	defer C.free(pixels)
	C.mujica_application_set_icon(C.mujica_status_icon{size: C.int(tile.Size), rgba: (*C.uchar)(pixels)})
}
