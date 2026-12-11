// Package ipa inspects an iOS application archive without extracting its contents.
package ipa

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"howett.net/plist"
)

const maxPlistBytes = 4 << 20

type Info struct {
	File       string `json:"file"`
	BundleID   string `json:"bundle_id"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	Build      string `json:"build"`
	MinimumOS  string `json:"minimum_ios"`
	Arch       string `json:"arch,omitempty"`
	CodeSigned bool   `json:"code_signed"`
	Bytes      int64  `json:"bytes"`
}

func Inspect(path string) (Info, error) {
	f, err := os.Open(path)
	if err != nil {
		return Info{}, err
	}
	defer f.Close()
	s, err := f.Stat()
	if err != nil {
		return Info{}, err
	}
	if !s.Mode().IsRegular() {
		return Info{}, errors.New("IPA 必须是普通文件")
	}
	info, err := Read(f, s.Size())
	info.File = filepath.Base(path)
	return info, err
}

func Read(reader io.ReaderAt, size int64) (Info, error) {
	result := Info{Bytes: size}
	z, err := zip.NewReader(reader, size)
	if err != nil {
		return result, fmt.Errorf("不是有效的 IPA / ZIP：%w", err)
	}
	var candidate *zip.File
	for _, entry := range z.File {
		parts := strings.Split(entry.Name, "/")
		if len(parts) != 3 || parts[0] != "Payload" || !strings.HasSuffix(parts[1], ".app") || parts[2] != "Info.plist" {
			continue
		}
		if candidate != nil {
			return result, errors.New("IPA 包含多个主应用 Info.plist，无法确定安装目标")
		}
		candidate = entry
	}
	if candidate == nil {
		return result, errors.New("IPA 缺少 Payload/<应用>.app/Info.plist")
	}
	if candidate.UncompressedSize64 > maxPlistBytes {
		return result, errors.New("Info.plist 超出 4 MiB 检查上限")
	}
	r, err := candidate.Open()
	if err != nil {
		return result, fmt.Errorf("打开 Info.plist：%w", err)
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, maxPlistBytes+1))
	if err != nil {
		return result, fmt.Errorf("读取 Info.plist：%w", err)
	}
	if len(data) > maxPlistBytes {
		return result, errors.New("Info.plist 解压后超出检查上限")
	}
	var metadata struct {
		BundleID    string   `plist:"CFBundleIdentifier"`
		DisplayName string   `plist:"CFBundleDisplayName"`
		Name        string   `plist:"CFBundleName"`
		Version     string   `plist:"CFBundleShortVersionString"`
		Build       string   `plist:"CFBundleVersion"`
		MinimumOS   string   `plist:"MinimumOSVersion"`
		Platforms   []string `plist:"CFBundleSupportedPlatforms"`
		Platform    string   `plist:"DTPlatformName"`
		Executable  string   `plist:"CFBundleExecutable"`
	}
	if _, err := plist.Unmarshal(data, &metadata); err != nil {
		return result, fmt.Errorf("解析 Info.plist：%w", err)
	}
	if !ValidBundleID(metadata.BundleID) {
		return result, errors.New("IPA 缺少有效的 CFBundleIdentifier")
	}
	if strings.EqualFold(metadata.Platform, "iphonesimulator") {
		return result, errors.New("这是 iOS Simulator 包，不能安装到完整 iOS 客体")
	}
	if len(metadata.Platforms) > 0 {
		device := false
		for _, p := range metadata.Platforms {
			if p == "iPhoneOS" {
				device = true
			}
		}
		if !device {
			return result, errors.New("IPA 的目标平台不是 iPhoneOS")
		}
	}
	result.BundleID = metadata.BundleID
	result.Name = metadata.DisplayName
	if result.Name == "" {
		result.Name = metadata.Name
	}
	if result.Name == "" {
		result.Name = result.BundleID
	}
	result.Version = metadata.Version
	result.Build = metadata.Build
	result.MinimumOS = metadata.MinimumOS
	meta, err := inspectExecutable(z, strings.TrimSuffix(candidate.Name, "Info.plist"), metadata.Executable)
	if err != nil {
		return result, err
	}
	result.Arch = meta.arch
	result.CodeSigned = meta.codeSigned
	return result, nil
}

func ValidBundleID(value string) bool {
	if value == "" || len(value) > 255 {
		return false
	}
	for _, c := range value {
		if c > unicode.MaxASCII || !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}
