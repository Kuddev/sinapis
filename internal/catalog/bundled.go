package catalog

import (
	_ "embed"
	"fmt"
	"sync"
)

// These are the exact upstream files at LinuxCommit and CLICommit (MIT).
// 固定提交的支持目录随程序发布，打开向导不应依赖 GitHub 或 Apple 的响应速度。
//
//go:embed pinned/compatibility.json
var bundledCompatibility []byte

//go:embed pinned/firmware.swift.txt
var bundledFirmware []byte

var bundledLinux = sync.OnceValues(func() ([]Version, error) {
	return parseSources(bundledCompatibility, bundledFirmware, false)
})
var bundledMac = sync.OnceValues(func() ([]Version, error) {
	return parseSources(bundledCompatibility, bundledFirmware, true)
})

// Bundled returns supported pairings without I/O. Sizes and digests remain
// unknown until Apple supplies them; a URL is never treated as a checksum.
func Bundled(system, hostOS, hostArch string) ([]Version, error) {
	mac, err := supportedHost(system, hostOS, hostArch)
	if err != nil {
		return nil, err
	}
	read := bundledLinux
	if mac {
		read = bundledMac
	}
	versions, err := read()
	if err != nil {
		return nil, err
	}
	versions = append([]Version(nil), versions...)
	configureHost(versions, hostOS, mac)
	sortVersions(versions)
	return versions, nil
}

// Resolve accepts the wizard's pairing ID or the CLI's explicit iOS version.
func Resolve(system, hostOS, hostArch, model, selected string) (Version, error) {
	versions, err := Bundled(system, hostOS, hostArch)
	if err != nil {
		return Version{}, err
	}
	for _, v := range versions {
		if v.Model == model && (v.ID == selected || v.Version == selected) {
			return v, nil
		}
	}
	return Version{}, fmt.Errorf("没有受支持的机型和系统组合：%s / %s", model, selected)
}
