package nativecomponents

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/store"
)

// Base names the installed runtime, optional restore helper and boot ROMs.
// The firmware builder and guest payload are separate dependencies.
type Base struct {
	Runtime       string
	RestoreHelper string
	OpenAVB       string
	OpenSEP       string
}

func (i Installer) EnsureBase(ctx context.Context, platform, localRuntime string, packages []Package, emit func(store.Progress)) (Base, error) {
	var result Base
	needed := map[string]bool{"ios-engine": true, "ios-boot-roms": true}
	switch platform {
	case "windows-amd64":
		needed["ios-restore"] = true
	case "linux-amd64":
	default:
		return result, errors.New("unsupported native component platform")
	}
	if len(packages) != len(needed) {
		return result, errors.New("incomplete native component plan")
	}
	for _, p := range packages {
		if !needed[p.ID] || p.Platform != platform {
			return result, errors.New("invalid native component plan for this host")
		}
		delete(needed, p.ID)
		if _, err := p.key(); err != nil {
			return result, err
		}
	}
	for _, p := range packages {
		// 使用随包提供的 FastQVM 时仍需独立校验和安装恢复工具与引导 ROM。
		if p.ID == "ios-engine" && localRuntime != "" {
			result.Runtime = localRuntime
			continue
		}
		installed, err := i.Ensure(ctx, p, emit)
		if err != nil {
			return Base{}, err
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
