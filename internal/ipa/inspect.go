// Package ipa inspects an iOS application archive without extracting its contents.
package ipa

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
	"howett.net/plist"
)

const maxPlistBytes = 4 << 20

type Info struct {
	File                 string   `json:"file"`
	BundleID             string   `json:"bundle_id"`
	Name                 string   `json:"name"`
	Executable           string   `json:"executable"`
	Version              string   `json:"version"`
	Build                string   `json:"build"`
	MinimumOS            string   `json:"minimum_ios"`
	Arch                 string   `json:"arch,omitempty"`
	CodeSigned           bool     `json:"code_signed"`
	Bytes                int64    `json:"bytes"`
	Binaries             []Binary `json:"binaries,omitempty"`
	MissingWeakLibraries []string `json:"missing_weak_libraries,omitempty"`
}

// Binary records one bundle executable or embedded dynamic library. Slices
// include non-device variants so diagnostics can explain a universal build.
type Binary struct {
	Families  []int           `json:"device_families,omitempty"`
	Path      string          `json:"path"`
	BundleID  string          `json:"bundle_id,omitempty"`
	MinimumOS string          `json:"minimum_os,omitempty"`
	Required  map[string]bool `json:"required_capabilities,omitempty"`
	Slices    []Slice         `json:"slices"`
	Watch     bool            `json:"watch,omitempty"`
}

type metadata struct {
	Families    any      `plist:"UIDeviceFamily"`
	BundleID    string   `plist:"CFBundleIdentifier"`
	DisplayName string   `plist:"CFBundleDisplayName"`
	Name        string   `plist:"CFBundleName"`
	Version     string   `plist:"CFBundleShortVersionString"`
	Build       string   `plist:"CFBundleVersion"`
	MinimumOS   string   `plist:"MinimumOSVersion"`
	Platforms   []string `plist:"CFBundleSupportedPlatforms"`
	Platform    string   `plist:"DTPlatformName"`
	Executable  string   `plist:"CFBundleExecutable"`
	Required    any      `plist:"UIRequiredDeviceCapabilities"`
}

func Inspect(path string) (Info, error) {
	return InspectContext(context.Background(), path)
}

func InspectContext(ctx context.Context, path string) (Info, error) {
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
	info, err := ReadContext(ctx, f, s.Size())
	info.File = filepath.Base(path)
	return info, err
}

func Read(reader io.ReaderAt, size int64) (Info, error) {
	return ReadContext(context.Background(), reader, size)
}

func ReadContext(ctx context.Context, reader io.ReaderAt, size int64) (Info, error) {
	a, err := openArchive(ctx, reader, size)
	if err != nil {
		return Info{}, err
	}
	return a.scan(ctx, Options{})
}

type archive struct {
	preview *CompatibilityPlan
	zip     *zip.Reader
	root    string
	size    int64
	files   map[string]*zip.File
	targets []string
	remove  map[string]string
}

func openArchive(ctx context.Context, reader io.ReaderAt, size int64) (*archive, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	z, err := zip.NewReader(reader, size)
	if err != nil {
		return nil, fmt.Errorf("不是有效的 IPA / ZIP：%w", err)
	}
	if len(z.File) > 250000 {
		return nil, errors.New("IPA 文件数量超出检查上限")
	}
	a := &archive{zip: z, size: size, files: make(map[string]*zip.File, len(z.File)), remove: make(map[string]string)}
	directories := make(map[string]bool, len(z.File))
	var total uint64
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(f.Name, "/")
		if !fs.ValidPath(name) || name == "." || len(name) > 4096 || strings.ContainsAny(name, "\\:\x00\r\n") || (!f.Mode().IsRegular() && !f.Mode().IsDir()) || f.Flags&1 != 0 {
			return nil, fmt.Errorf("IPA 条目路径、类型或 ZIP 加密标志无效：%q", f.Name)
		}
		if path.Base(name) == "Info.plist" && path.Dir(path.Dir(name)) == "Payload" && strings.HasSuffix(path.Dir(name), ".app") {
			if a.root != "" {
				return nil, errors.New("IPA 包含多个主应用 Info.plist，无法确定安装目标")
			}
			a.root = path.Dir(name) + "/"
		}
		key := strings.ToLower(norm.NFC.String(name))
		if _, exists := directories[key]; exists {
			return nil, fmt.Errorf("IPA 路径重复：%s", name)
		}
		directories[key] = f.Mode().IsDir()
		if f.UncompressedSize64 > 64<<30-total {
			return nil, errors.New("IPA 解压总量超出 64 GiB 检查上限")
		}
		total += f.UncompressedSize64
		a.files[f.Name] = f
	}
	if a.root == "" {
		return nil, errors.New("IPA 缺少 Payload/<应用>.app/Info.plist")
	}
	for name := range directories {
		for i := range name {
			if name[i] == '/' {
				if dir, exists := directories[name[:i]]; exists && !dir {
					return nil, fmt.Errorf("IPA 文件与目录冲突：%s", name[:i])
				}
			}
		}
	}
	// Discover bundle roots from every member, including bundles missing
	// their plist. Do not infer an executable from arbitrary resource files.
	targets := map[string]bool{}
	for name := range a.files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rel, ok := strings.CutPrefix(name, a.root)
		if !ok {
			continue
		}
		var folder string
		for rel != "" {
			child, tail, slash := strings.Cut(rel, "/")
			if folder == "Frameworks" && strings.HasSuffix(child, ".framework") ||
				(folder == "PlugIns" || folder == "Extensions") && strings.HasSuffix(child, ".appex") ||
				(folder == "Watch" || folder == "AppClips") && strings.HasSuffix(child, ".app") {
				if slash {
					targets[name[:len(name)-len(tail)]] = true
				} else {
					targets[name+"/"] = true
				}
			}
			folder, rel = child, tail
		}
		if strings.HasSuffix(name, ".dylib") {
			targets[name] = true
		}
		if len(targets) > 1024 {
			return nil, errors.New("IPA 嵌套组件数量超出上限")
		}
	}
	a.targets = []string{a.root}
	for target := range targets {
		a.targets = append(a.targets, target)
	}
	slices.Sort(a.targets[1:])
	return a, nil
}

func readMetadata(ctx context.Context, f *zip.File) (metadata, error) {
	var m metadata
	if f == nil || !f.Mode().IsRegular() {
		return m, errors.New("缺少常规文件 Info.plist")
	}
	if f.UncompressedSize64 > maxPlistBytes {
		return m, errors.New("Info.plist 超出 4 MiB 检查上限")
	}
	r, err := f.Open()
	if err != nil {
		return m, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(contextReader{ctx, r}, maxPlistBytes+1))
	if err != nil {
		return m, err
	}
	if len(data) > maxPlistBytes {
		return m, errors.New("Info.plist 解压后超出检查上限")
	}
	if _, err := plist.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("解析 Info.plist：%w", err)
	}
	if !ValidBundleID(m.BundleID) {
		return m, errors.New("缺少有效的 CFBundleIdentifier")
	}
	return m, nil
}

func (m metadata) checkPlatform(watch bool) error {
	want := "iPhoneOS"
	if watch {
		want = "WatchOS"
	}
	platform := strings.ToLower(m.Platform)
	if strings.Contains(platform, "simulator") {
		return fmt.Errorf("%s: %w", want, ErrSimulatorBinary)
	}
	if platform != "" && !strings.EqualFold(m.Platform, want) || len(m.Platforms) > 0 && !slices.ContainsFunc(m.Platforms, func(s string) bool { return strings.EqualFold(s, want) }) {
		if slices.ContainsFunc(m.Platforms, func(s string) bool { return strings.Contains(strings.ToLower(s), "simulator") }) {
			return fmt.Errorf("%s: %w", want, ErrSimulatorBinary)
		}
		return fmt.Errorf("%w，要求 %s", ErrPlatform, want)
	}
	return nil
}

func (a *archive) scan(ctx context.Context, opts Options) (Info, error) {
	result := Info{Bytes: a.size}
	var budget libraryBudget
	var buffered bool
	for _, target := range a.targets {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		var m metadata
		var err error
		file := target
		watch := strings.HasPrefix(target, a.root+"Watch/")
		kind := uint32(mhDylib)
		if strings.HasSuffix(target, "/") {
			m, err = readMetadata(ctx, a.files[target+"Info.plist"])
			if err != nil {
				return result, fmt.Errorf("%sInfo.plist: %w", target, err)
			}
			if target == a.root {
				result.BundleID, result.Name, result.Executable = m.BundleID, m.DisplayName, m.Executable
				if result.Name == "" {
					result.Name = m.Name
				}
				if result.Name == "" {
					result.Name = m.BundleID
				}
				result.Version, result.Build, result.MinimumOS = m.Version, m.Build, m.MinimumOS
				if err := m.checkPlatform(false); err != nil && a.preview == nil {
					return result, fmt.Errorf("%sInfo.plist: %w", target, err)
				}
			}
			if m.Executable == "" || m.Executable == "." || m.Executable == ".." || strings.ContainsAny(m.Executable, "/\\\x00") {
				return result, fmt.Errorf("%sInfo.plist: 缺少有效的 CFBundleExecutable", target)
			}
			file += m.Executable
			if !strings.HasSuffix(target, ".framework/") {
				kind = mhExecute
			}
		}
		families, err := deviceFamilies(m.Families)
		if err != nil {
			return result, fmt.Errorf("%sInfo.plist: %w", target, err)
		}
		required, err := capabilities(m.Required)
		if err != nil {
			return result, fmt.Errorf("%sInfo.plist: %w", target, err)
		}
		if m.MinimumOS != "" {
			if _, err := versionParts(m.MinimumOS); err != nil {
				return result, fmt.Errorf("%sInfo.plist MinimumOSVersion: %w", target, err)
			}
		}
		member := a.files[file]
		// The Mach-O parser walks load commands and skips to signature
		// offsets. Coalesce small reads only once we encounter large code.
		if !buffered && member != nil && member.CompressedSize64 >= 128<<10 {
			stream := &memberStream{ctx: ctx}
			a.zip.RegisterDecompressor(zip.Store, stream.store)
			a.zip.RegisterDecompressor(zip.Deflate, stream.deflate)
			buffered = true
		}
		meta, err := inspectExecutable(ctx, member, kind, watch)
		b := Binary{Path: file, Families: families, BundleID: m.BundleID, Required: required, MinimumOS: m.MinimumOS, Slices: meta.slices, Watch: watch}
		if err == nil {
			err = m.checkPlatform(watch)
		}
		if err == nil && target != a.root && !meta.codeSigned && opts.Signer == "" && a.preview == nil {
			err = ErrUnsigned
		}
		if err == nil {
			_, err = b.check(opts.Device)
		}
		if target == a.root {
			result.Arch, result.CodeSigned = meta.arch, meta.codeSigned
		}
		if a.omit(target, opts, err) {
			continue
		}
		if err != nil {
			if a.preview != nil {
				a.preview.block(file, err)
				continue
			}
			return result, fmt.Errorf("%s: %w", file, err)
		}
		if err := budget.add(b.Slices); err != nil {
			return result, err
		}
		result.Binaries = append(result.Binaries, b)
	}
	for {
		// A later component can disqualify its entire enclosing extension.
		result.Binaries = slices.DeleteFunc(result.Binaries, func(b Binary) bool { return a.removed(b.Path) })
		target, err := result.checkLibraries(ctx, opts.Device, &budget)
		if err == nil || !a.omit(target, opts, err) {
			return result, err
		}
	}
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
