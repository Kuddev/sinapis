package nativeios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/iosbuild"
)

// Bind the digest to the bytes decoded, even if the manifest is later replaced.
func readPayloadJSON(name string, value any) (string, error) {
	data, digest, err := readPayloadDocument(name)
	if err != nil {
		return "", err
	}
	return digest, decodeJSON(bytes.NewReader(data), value)
}

func readPayloadDocument(name string) ([]byte, string, error) {
	if info, err := os.Lstat(name); err != nil || !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("清单必须是普通文件：%s", name)
	}
	data, err := readSmall(name, 32<<20)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:]), nil
}

func readBulkManifest(dir, name string) (InstallPayload, error) {
	pins := cryptex23G90()
	if name == "" {
		return InstallPayload{Schema: 1, Model: pins.Model, Version: pins.Version, Build: pins.Build}, nil
	}
	var base InstallPayload
	if !absolute(name) || filepath.Dir(name) != filepath.Clean(dir) {
		return base, errors.New("输出必须与基础清单位于同一目录")
	}
	if err := readJSONLimit(name, &base, 32<<20); err != nil {
		return base, err
	}
	return base, checkBulkManifest(base)
}

func checkBulkManifest(base InstallPayload) error {
	pins := cryptex23G90()
	if base.Schema != 1 || base.Model != pins.Model || base.Version != pins.Version || base.Build != pins.Build {
		return errors.New("基础清单与 iPhone17,3 23G90 不匹配")
	}
	return checkPayloadLayout(base)
}

func publishBulkManifest(ctx context.Context, stage, output string, p InstallPayload) error {
	manifest := filepath.Join(stage, ".bulk.json")
	if err := writeJSON(manifest, p); err != nil {
		return err
	}
	defer os.Remove(manifest)
	if info, err := os.Stat(manifest); err != nil || info.Size() > 32<<20 {
		return errors.New("生成的清单不可读或超过 32 MiB")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Link(manifest, output)
}

// CheckInstallPayload applies the same admission checks used before ramdisk boot.
// File hashes establish prepared bytes; the guest still verifies its own build
// and the original replacement hashes before installation.
func CheckInstallPayload(ctx context.Context, directory string, payload InstallPayload, model, version, apfsHelper string) error {
	if payload.Schema != 1 || payload.Model != model || payload.Version != version || payload.Build == "" {
		return errors.New("CFW payload model/version/build does not match this task")
	}
	if err := checkPayloadLayout(payload); err != nil {
		return err
	}
	if err := checkInstallComponents(payload); err != nil {
		return err
	}
	return checkPayloadSources(ctx, directory, payload, apfsHelper)
}

const systemOSRoot = "/mnt1/System/Cryptexes/OS"

// The early loader looks outside the mounted Cryptex. Keep these relative
// to the installed System volume, not the ramdisk's /mnt1 mount point.
var systemDyldAliases = [...]GuestAlias{
	{Path: "/mnt1/System/Library/Caches/com.apple.dyld", Target: "../../../System/Cryptexes/OS/System/Library/Caches/com.apple.dyld"},
	{Path: "/mnt1/System/DriverKit/System/Library/dyld", Target: "../../../../System/Cryptexes/OS/System/DriverKit/System/Library/dyld"},
}

func checkInstallComponents(payload InstallPayload) error {
	required := []string{
		"/mnt1/sbin/launchd", "/mnt1/usr/bin/vphoned",
		"/mnt1/System/Library/LaunchDaemons/vphoned.plist",
		"/mnt1/System/Library/xpc/launchd.plist",
		"/mnt1" + graphicsRoot + graphicsDriver,
	}
	if payload.Version == "26.6.2" {
		required = append(required, "/mnt1/usr/libexec/seputil", "/mnt1/usr/libexec/launchd_cache_loader", "/mnt1/usr/libexec/mobileactivationd")
	}
	const gpu = "/mnt1" + graphicsRoot
	if payload.Build == "23G90" {
		required = append(required, gpu+"Info.plist", gpu+"_CodeSignature/CodeResources", gpu+graphicsPlugin)
	}
	present := make(map[string]bool, len(payload.Files))
	preboot := false
	for _, file := range payload.Files {
		if payload.Build == "23G90" && strings.HasPrefix(file.Target, gpu) {
			switch strings.TrimPrefix(file.Target, gpu) {
			case graphicsDriver, graphicsPlugin:
				if file.Mode&0111 == 0 || file.Bytes <= 0 {
					return fmt.Errorf("missing executable graphics component: %s", file.Target)
				}
			case "Info.plist", "_CodeSignature/CodeResources":
				if file.Bytes <= 0 {
					return fmt.Errorf("empty graphics metadata: %s", file.Target)
				}
			}
		}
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
	if payload.Build == "23G90" {
		for _, want := range systemDyldAliases {
			found := false
			for _, alias := range payload.Aliases {
				if alias.Path == want.Path && alias.Target == want.Target {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("missing or incorrect SystemOS dyld alias: %s -> %s", want.Path, want.Target)
			}
		}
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
	links := make(map[string]string, len(payload.Aliases))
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
		links[alias.Path] = resolved
	}
	// SystemOS links libstdc++.dylib via a second alias. Bound resolution
	// independently of manifest order and require an installed final target.
	for name := range links {
		for hops := 0; !installed[name]; hops++ {
			if hops >= 32 {
				return errors.New("CFW alias chain is cyclic or too deep")
			}
			name = links[name]
			if name == "" {
				return errors.New("CFW alias target must be an explicitly installed library")
			}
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
