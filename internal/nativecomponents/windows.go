package nativecomponents

import (
	"context"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/store"
)

// WindowsBase names the installed runtime, restore helper and boot ROMs. The
// firmware builder and guest payload are separate preparation dependencies.
type WindowsBase struct {
	Runtime       string
	RestoreHelper string
	OpenAVB       string
	OpenSEP       string
}

func (i Installer) EnsureWindowsBase(ctx context.Context, emit func(store.Progress)) (WindowsBase, error) {
	var result WindowsBase
	for _, p := range WindowsPackages() {
		installed, err := i.Ensure(ctx, p, emit)
		if err != nil {
			return WindowsBase{}, err
		}
		switch p.ID {
		case "ios-engine":
			result.Runtime = installed.Directory
		case "ios-restore":
			result.RestoreHelper = filepath.Join(installed.Directory, "sinapis-restore-core.exe")
		case "ios-boot-roms":
			result.OpenAVB = filepath.Join(installed.Directory, "OpenAVB", "OpenAVB.bin")
			result.OpenSEP = filepath.Join(installed.Directory, "OpenSEP", "OpenSEP.bin")
		}
	}
	return result, nil
}
