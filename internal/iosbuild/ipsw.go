package iosbuild

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"howett.net/plist"
)

const maxManifestBytes = 16 << 20

type FirmwareInfo struct {
	Version       string   `json:"version"`
	Build         string   `json:"build"`
	Products      []string `json:"products"`
	Boards        []string `json:"boards"`
	ArchiveBytes  int64    `json:"archive_bytes"`
	ExpandedBytes int64    `json:"expanded_bytes"`
}

type buildManifest struct {
	ProductVersion        string   `plist:"ProductVersion"`
	ProductBuildVersion   string   `plist:"ProductBuildVersion"`
	SupportedProductTypes []string `plist:"SupportedProductTypes"`
	BuildIdentities       []struct {
		Info struct {
			DeviceClass string `plist:"DeviceClass"`
		} `plist:"Info"`
	} `plist:"BuildIdentities"`
}

// InspectIPSW checks structure and the selected product/board identity. It does
// not authenticate Apple's restore ticket or treat a computed local hash as an
// official checksum. expectedBoard can be vphone600ap for the selected cloudOS.
func InspectIPSW(filename, expectedProduct, expectedBoard string) (FirmwareInfo, error) {
	return inspectIPSW(filename, expectedProduct, expectedBoard, nil)
}

// InspectCloudOSForMerge reports the bytes ExtractCloudOSForMerge would write.
func InspectCloudOSForMerge(filename string) (FirmwareInfo, error) {
	return inspectIPSW(filename, "", "vphone600ap", CloudOSMergeMatcher)
}

func inspectIPSW(filename, expectedProduct, expectedBoard string, match func(string) bool) (FirmwareInfo, error) {
	var info FirmwareInfo
	f, err := os.Open(filename)
	if err != nil {
		return info, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return info, err
	}
	if !stat.Mode().IsRegular() {
		return info, errors.New("IPSW 必须是普通文件")
	}
	reader, err := zip.NewReader(f, stat.Size())
	if err != nil {
		return info, err
	}
	return inspectArchive(reader, stat.Size(), expectedProduct, expectedBoard, match)
}

func inspectArchive(reader *zip.Reader, archiveBytes int64, expectedProduct, expectedBoard string, match func(string) bool) (FirmwareInfo, error) {
	info := FirmwareInfo{ArchiveBytes: archiveBytes}
	seen := map[string]bool{}
	var expanded uint64
	var manifest *zip.File
	for _, entry := range reader.File {
		if err := safeArchiveName(entry.Name); err != nil {
			return info, err
		}
		key := strings.ToLower(strings.TrimSuffix(entry.Name, "/"))
		if seen[key] {
			return info, fmt.Errorf("IPSW 路径重复：%s", entry.Name)
		}
		seen[key] = true
		if entry.Mode()&os.ModeSymlink != 0 || (!entry.Mode().IsRegular() && !entry.FileInfo().IsDir()) {
			return info, fmt.Errorf("IPSW 包含非普通条目：%s", entry.Name)
		}
		if entry.UncompressedSize64 > 128<<30-expanded {
			return info, errors.New("IPSW 解包后超过 128 GiB")
		}
		expanded += entry.UncompressedSize64
		if match == nil || match(entry.Name) && !entry.FileInfo().IsDir() {
			info.ExpandedBytes += int64(entry.UncompressedSize64)
		}
		if entry.Name == "BuildManifest.plist" {
			manifest = entry
		}
	}
	if manifest == nil || manifest.UncompressedSize64 > maxManifestBytes {
		return info, errors.New("IPSW 缺少有界 BuildManifest.plist")
	}
	body, err := manifest.Open()
	if err != nil {
		return info, err
	}
	data, err := io.ReadAll(io.LimitReader(body, maxManifestBytes+1))
	body.Close()
	if err != nil {
		return info, err
	}
	if len(data) > maxManifestBytes {
		return info, errors.New("BuildManifest.plist 过大")
	}
	var decoded buildManifest
	if _, err := plist.Unmarshal(data, &decoded); err != nil {
		return info, fmt.Errorf("读取 BuildManifest：%w", err)
	}
	if decoded.ProductVersion == "" || decoded.ProductBuildVersion == "" || len(decoded.SupportedProductTypes) == 0 {
		return info, errors.New("BuildManifest 缺少版本、build 或机型")
	}
	info.Version, info.Build, info.Products = decoded.ProductVersion, decoded.ProductBuildVersion, decoded.SupportedProductTypes
	for _, identity := range decoded.BuildIdentities {
		if board := identity.Info.DeviceClass; board != "" && !contains(info.Boards, board) {
			info.Boards = append(info.Boards, board)
		}
	}
	if expectedProduct != "" && !contains(info.Products, expectedProduct) {
		return info, fmt.Errorf("IPSW 不包含机型 %s", expectedProduct)
	}
	if expectedBoard != "" && !contains(info.Boards, expectedBoard) {
		return info, fmt.Errorf("IPSW 不包含所需固件板型 %s", expectedBoard)
	}
	return info, nil
}

func contains(items []string, want string) bool {
	for _, s := range items {
		if s == want {
			return true
		}
	}
	return false
}

func safeArchiveName(name string) error {
	clean := strings.TrimSuffix(name, "/")
	if clean == "" || strings.ContainsAny(clean, "\\:\x00") || strings.HasPrefix(clean, "/") || path.Clean(clean) != clean {
		return fmt.Errorf("IPSW 路径无效：%q", name)
	}
	for _, part := range strings.Split(clean, "/") {
		if part == "." || part == ".." || strings.TrimRight(part, ". ") != part {
			return fmt.Errorf("IPSW 路径无效：%q", name)
		}
		base := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
			return fmt.Errorf("IPSW 包含 Windows 保留名称：%q", name)
		}
	}
	return nil
}

type ExtractResult struct {
	FirmwareInfo
	Directory        string `json:"directory"`
	ObservedSHA256   string `json:"observed_sha256"`
	ChecksumVerified bool   `json:"checksum_verified"`
}

// ExtractIPSW extracts into a newly claimed directory. expectedSHA256 must come
// from trusted metadata if supplied. An empty hash keeps ChecksumVerified false;
// the native restore engine must validate Apple's manifest and restore ticket.
func ExtractIPSW(ctx context.Context, filename, destination, expectedProduct, expectedBoard, expectedSHA256 string, progress func(int64, int64)) (ExtractResult, error) {
	return extractIPSW(ctx, filename, destination, expectedProduct, expectedBoard, expectedSHA256, nil, progress)
}

// ExtractCloudOSForMerge hashes and checks the same whole archive as ExtractIPSW
// but writes only the donor components used by MergeRestoreTree.
func ExtractCloudOSForMerge(ctx context.Context, filename, destination, expectedSHA256 string, progress func(int64, int64)) (ExtractResult, error) {
	return extractIPSW(ctx, filename, destination, "", "vphone600ap", expectedSHA256, CloudOSMergeMatcher, progress)
}

func extractIPSW(ctx context.Context, filename, destination, expectedProduct, expectedBoard, expectedSHA256 string, match func(string) bool, progress func(int64, int64)) (ExtractResult, error) {
	var result ExtractResult
	if !filepath.IsAbs(destination) {
		return result, errors.New("固件输出目录必须是绝对路径")
	}
	if expectedSHA256 != "" {
		raw, e := hex.DecodeString(expectedSHA256)
		if e != nil || len(raw) != sha256.Size {
			return result, errors.New("预期 SHA-256 无效")
		}
	}
	f, err := os.Open(filename)
	if err != nil {
		return result, err
	}
	defer f.Close()
	h := sha256.New()
	buffer := make([]byte, firmwareChunk)
	if _, err = copyFirmware(ctx, h, f, buffer); err != nil {
		return result, err
	}
	observed := hex.EncodeToString(h.Sum(nil))
	if expectedSHA256 != "" && !strings.EqualFold(observed, expectedSHA256) {
		return result, errors.New("IPSW SHA-256 与可信元数据不符")
	}
	stat, err := f.Stat()
	if err != nil {
		return result, err
	}
	reader, err := zip.NewReader(f, stat.Size())
	if err != nil {
		return result, err
	}
	info, err := inspectArchive(reader, stat.Size(), expectedProduct, expectedBoard, match)
	if err != nil {
		return result, err
	}
	if err = os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return result, err
	}
	if err = os.Mkdir(destination, 0700); err != nil {
		return result, fmt.Errorf("创建固件输出目录：%w", err)
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(destination)
		}
	}()
	root, err := os.OpenRoot(destination)
	if err != nil {
		return result, err
	}
	defer root.Close()
	var written int64
	lastDir := "."
	for _, entry := range reader.File {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if match != nil && !match(entry.Name) {
			continue
		}
		if entry.FileInfo().IsDir() {
			if err := root.MkdirAll(entry.Name, 0700); err != nil {
				return result, err
			}
			continue
		}
		if dir := path.Dir(entry.Name); dir != lastDir {
			if err := root.MkdirAll(dir, 0700); err != nil {
				return result, err
			}
			lastDir = dir
		}
		source, err := entry.Open()
		if err != nil {
			return result, err
		}
		out, err := root.OpenFile(entry.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			source.Close()
			return result, err
		}
		n, copyErr := copyFirmware(ctx, out, source, buffer)
		readErr, writeErr := source.Close(), out.Close()
		if copyErr != nil {
			return result, copyErr
		}
		if readErr != nil {
			return result, readErr
		}
		if writeErr != nil {
			return result, writeErr
		}
		if uint64(n) != entry.UncompressedSize64 {
			return result, errors.New("IPSW 条目长度不符")
		}
		written += n
		if progress != nil {
			progress(written, info.ExpandedBytes)
		}
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	complete = true
	return ExtractResult{FirmwareInfo: info, Directory: destination, ObservedSHA256: observed, ChecksumVerified: expectedSHA256 != ""}, nil
}
