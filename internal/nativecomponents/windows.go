package nativecomponents

import (
	"context"
	"errors"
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

func (i Installer) EnsureWindowsBase(ctx context.Context, packages []Package, emit func(store.Progress)) (WindowsBase, error) {
	var result WindowsBase
	needed := map[string]bool{"ios-engine": true, "ios-restore": true, "ios-boot-roms": true}
	if len(packages) != len(needed) {
		return result, errors.New("Windows component plan requires engine, restore and boot ROM packages")
	}
	for _, p := range packages {
		if !needed[p.ID] || p.Platform != "windows-amd64" {
			return result, errors.New("invalid Windows component plan")
		}
		delete(needed, p.ID)
		if _, err := p.key(); err != nil {
			return result, err
		}
	}
	for _, p := range packages {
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
