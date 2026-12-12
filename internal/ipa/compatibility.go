package ipa

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

var (
	ErrDeviceFamily = errors.New("UIDeviceFamily 不兼容")
	ErrMinimumOS    = errors.New("MinimumOSVersion 不兼容")
	ErrCapability   = errors.New("UIRequiredDeviceCapabilities 冲突")
)

// Device contains facts reported by the running guest. A missing capability
// is unknown, while a false capability is explicitly unavailable.
type Device struct {
	Family       int // 1 = iPhone, 2 = iPad, 0 = unknown iOS device
	Version      string
	Capabilities map[string]bool
}

func capabilities(value any) (map[string]bool, error) {
	invalid := errors.New("UIRequiredDeviceCapabilities 必须是能力名称数组或布尔值字典")
	var result map[string]bool
	switch v := value.(type) {
	case nil:
		return nil, nil
	case []any:
		result = make(map[string]bool, len(v))
		for _, item := range v {
			name, ok := item.(string)
			if !ok {
				return nil, invalid
			}
			result[name] = true
		}
	case map[string]any:
		result = make(map[string]bool, len(v))
		for name, item := range v {
			want, ok := item.(bool)
			if !ok {
				return nil, invalid
			}
			result[name] = want
		}
	default:
		return nil, invalid
	}
	for name := range result {
		if name == "" || len(name) > 128 || strings.ContainsAny(name, " \t\r\n\x00") {
			return nil, invalid
		}
	}
	return result, nil
}

func versionParts(v string) ([4]uint32, error) {
	var parts [4]uint32
	fields := strings.Split(v, ".")
	if len(fields) <= len(parts) {
		for i, f := range fields {
			n, err := strconv.ParseUint(f, 10, 32)
			if err != nil {
				return parts, fmt.Errorf("无效版本号 %q", v)
			}
			parts[i] = uint32(n)
		}
		return parts, nil
	}
	return parts, fmt.Errorf("无效版本号 %q", v)
}

func (b Binary) check(d Device) ([]string, error) {
	if b.Watch {
		return nil, nil
	}
	var unknown []string
	if len(b.Families) > 0 {
		phone, pad := slices.Contains(b.Families, 1), slices.Contains(b.Families, 2)
		if !phone && !pad || d.Family != 0 && !slices.Contains(b.Families, d.Family) {
			return nil, fmt.Errorf("%w: 组件支持 %v，目标设备族 %d", ErrDeviceFamily, b.Families, d.Family)
		}
		if d.Family == 0 && phone != pad {
			unknown = append(unknown, "UIDeviceFamily")
		}
	}
	for _, key := range slices.Sorted(maps.Keys(b.Required)) {
		have, known := d.Capabilities[key]
		if !known {
			switch key {
			case "arm64":
				have, known = true, true
			case "x86_64", "i386":
				known = true
			}
		}
		if !known {
			unknown = append(unknown, key)
		} else if have != b.Required[key] {
			return nil, fmt.Errorf("%w: %s=%t，设备为 %t", ErrCapability, key, b.Required[key], have)
		}
	}
	selected := b.deviceSlice(d)
	_, known := d.Capabilities["arm64e"]
	if selected.Arch == "" {
		return nil, fmt.Errorf("%w: 设备不支持 arm64e", ErrUnsupportedArch)
	}
	if selected.Arch == "arm64e" && !known {
		unknown = append(unknown, "arm64e")
	}
	if d.Version != "" {
		current, err := versionParts(d.Version)
		if err != nil {
			return nil, fmt.Errorf("客体 iOS 版本无效: %w", err)
		}
		for _, minimum := range []string{b.MinimumOS, selected.MinimumOS} {
			if minimum == "" {
				continue
			}
			needed, err := versionParts(minimum)
			if err != nil {
				return nil, err
			}
			if slices.Compare(needed[:], current[:]) > 0 {
				return nil, fmt.Errorf("%w: 需要 iOS %s 或更高版本，当前设备为 iOS %s", ErrMinimumOS, minimum, d.Version)
			}
		}
	}
	return unknown, nil
}

func (b Binary) deviceSlice(d Device) Slice {
	// Prefer arm64e only when the device advertises it. An older arm64
	// slice can have a lower deployment target than the arm64e variant.
	var selected Slice
	arm64e, known := d.Capabilities["arm64e"]
	for _, s := range b.Slices {
		if b.Watch {
			if (s.Platform == 0 || s.Platform == platformWatchOS) &&
				(s.Arch == "arm64" || s.Arch == "arm64e" || s.Arch == "arm64_32" || s.Arch == "armv7k") {
				return s
			}
			continue
		}
		if s.Platform != 0 && s.Platform != platformIOS {
			continue
		}
		switch s.Arch {
		case "arm64":
			if selected.Arch == "" || !arm64e {
				selected = s
			}
		case "arm64e":
			if arm64e || (!known && selected.Arch == "") {
				selected = s
			}
		}
	}
	return selected
}

// HasAlternateSlices reports whether learning the guest's arm64e capability
// can change the selection made by offline inspection.
func (i Info) HasAlternateSlices() bool {
	preferE := Device{Capabilities: map[string]bool{"arm64e": true}}
	for _, b := range i.Binaries {
		if !b.Watch && b.deviceSlice(Device{}).Arch != b.deviceSlice(preferE).Arch {
			return true
		}
	}
	return false
}

// CheckDevice reports unknown requirements separately from known conflicts.
func (i Info) CheckDevice(d Device) ([]string, error) {
	return i.CheckDeviceContext(context.Background(), d)
}

// CheckDeviceContext refreshes optional library diagnostics for the slices
// selected by the running guest, which may prefer arm64e over arm64.
func (i *Info) CheckDeviceContext(ctx context.Context, d Device) ([]string, error) {
	var unknown []string
	for _, b := range i.Binaries {
		keys, err := b.check(d)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", b.Path, err)
		}
		unknown = append(unknown, keys...)
	}
	var budget libraryBudget
	if _, err := i.checkLibraries(ctx, d, &budget); err != nil {
		return nil, err
	}
	slices.Sort(unknown)
	return slices.Compact(unknown), nil
}

// deviceFamilies accepts only positive integer identifiers. Unknown future
// identifiers may accompany an iOS family in universal bundles.
func deviceFamilies(value any) ([]int, error) {
	if value == nil {
		return nil, nil
	}
	invalid := errors.New("UIDeviceFamily 必须为非空正整数数组")
	values, ok := value.([]any)
	if !ok || len(values) == 0 || len(values) > 64 {
		return nil, invalid
	}
	var out []int
	for _, v := range values {
		var n uint64
		switch x := v.(type) {
		case uint64:
			n = x
		case int64:
			n = uint64(x)
		default:
			return nil, invalid
		}
		if n < 1 || n > 65535 {
			return nil, invalid
		}
		out = append(out, int(n))
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}
