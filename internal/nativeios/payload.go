package nativeios

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/Kuddev/sinapis/internal/iosbuild"
)

// CheckInstallPayload applies the same admission checks used before ramdisk boot.
// File hashes establish prepared bytes; the guest still verifies its own build
// and the original replacement hashes before installation.
func CheckInstallPayload(ctx context.Context, directory string, payload InstallPayload, model, version string) error {
	if payload.Schema != 1 || payload.Model != model || payload.Version != version || payload.Build == "" {
		return errors.New("CFW payload model/version/build does not match this task")
	}
	if err := checkPayloadLayout(payload); err != nil {
		return err
	}
	if err := checkInstallComponents(payload); err != nil {
		return err
	}
	return iosbuild.CheckGuestFiles(ctx, directory, payload.Files)
}

func checkInstallComponents(payload InstallPayload) error {
	required := []string{
		"/mnt1/sbin/launchd", "/mnt1/usr/bin/vphoned",
		"/mnt1/System/Library/LaunchDaemons/vphoned.plist",
		"/mnt1/System/Library/xpc/launchd.plist",
		"/mnt1/System/Library/Extensions/AppleParavirtGPUMetalIOGPUFamily.bundle/AppleParavirtGPUMetalIOGPUFamily",
	}
	if payload.Version == "26.6.2" {
		required = append(required, "/mnt1/usr/libexec/seputil", "/mnt1/usr/libexec/launchd_cache_loader", "/mnt1/usr/libexec/mobileactivationd")
	}
	present := make(map[string]bool, len(payload.Files))
	preboot := false
	for _, file := range payload.Files {
		present[file.Target] = true
		preboot = preboot || strings.HasPrefix(file.Target, "/mnt6/")
	}
	for _, name := range required {
		if !present[name] {
			return fmt.Errorf("prepared CFW payload is missing %s", name)
		}
	}
	if !preboot {
		return errors.New("prepared CFW payload needs preboot files")
	}
	return nil
}

func checkPayloadLayout(payload InstallPayload) error {
	if len(payload.Files) == 0 || len(payload.Files) > 65536 || len(payload.Directories) > 65536 || len(payload.Aliases) > 65536 {
		return errors.New("invalid CFW payload entry count")
	}
	types := make(map[string]string)
	add := func(name, kind string) error {
		if !iosbuild.ValidGuestTarget(name) {
			return fmt.Errorf("invalid CFW %s path: %s", kind, name)
		}
		if old, exists := types[name]; exists {
			return fmt.Errorf("CFW %s conflicts with %s: %s", kind, old, name)
		}
		types[name] = kind
		return nil
	}
	// Include implicit directories so aliases can target an installed subtree.
	installed := make(map[string]bool)
	for _, file := range payload.Files {
		if err := add(file.Target, "file"); err != nil {
			return err
		}
		for name := file.Target; name != "/"; name = path.Dir(name) {
			installed[name] = true
		}
	}
	directoryOrder := make(map[string]int)
	for i, directory := range payload.Directories {
		if err := add(directory.Path, "directory"); err != nil {
			return err
		}
		if strings.ContainsAny(directory.ReplaceSymlinkTarget, "\x00\r\n") {
			return errors.New("invalid CFW directory replacement target")
		}
		directoryOrder[directory.Path] = i
	}
	for _, alias := range payload.Aliases {
		if err := add(alias.Path, "alias"); err != nil {
			return err
		}
		resolved := path.Clean(path.Join(path.Dir(alias.Path), alias.Target))
		if path.IsAbs(alias.Target) {
			resolved = path.Clean("/mnt1" + alias.Target)
		}
		if !strings.HasPrefix(alias.Path, "/mnt1/") || !strings.HasPrefix(resolved, "/mnt1/") || alias.Target == "" || strings.ContainsAny(alias.Target+alias.PreviousTarget, "\x00\r\n") {
			return errors.New("CFW aliases must remain on the guest System volume")
		}
		if !installed[resolved] {
			return errors.New("CFW alias target must be an explicitly installed library")
		}
	}
	for name := range types {
		for parent := path.Dir(name); parent != "/"; parent = path.Dir(parent) {
			if kind := types[parent]; kind != "" && kind != "directory" {
				return fmt.Errorf("CFW parent is a %s: %s", kind, parent)
			}
			if childIndex, ok := directoryOrder[name]; ok {
				if parentIndex, ok := directoryOrder[parent]; ok && parentIndex > childIndex {
					return fmt.Errorf("CFW directory must precede its child: %s", parent)
				}
			}
		}
	}
	return nil
}
