package ipa

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
)

// CompatibilityPlan is a dry run unless steps appear in Applied, which is
// populated only after archive readback and publication. No entitlement values
// or signer paths are included.
type CompatibilityPlan struct {
	Blockers []PlanStep `json:"blockers,omitempty"`
	Repairs  []PlanStep `json:"repairs,omitempty"`
	Applied  []PlanStep `json:"applied,omitempty"`
	Unknown  []string   `json:"unknown_capabilities,omitempty"`
	Weak     []string   `json:"missing_weak_libraries,omitempty"`
}

type PlanStep struct {
	Action string   `json:"action"`
	Path   string   `json:"path,omitempty"`
	Arch   string   `json:"arch,omitempty"`
	Keys   []string `json:"keys,omitempty"`
	Reason string   `json:"reason,omitempty"`
}

func (p *CompatibilityPlan) block(name string, err error) {
	code := "invalid_component"
	for _, v := range []struct {
		err  error
		code string
	}{
		{ErrEncrypted, "encrypted"}, {ErrSimulatorBinary, "simulator"}, {ErrUnsupportedArch, "architecture"},
		{ErrPlatform, "platform"}, {ErrMinimumOS, "minimum_os"}, {ErrDeviceFamily, "device_family"},
		{ErrCapability, "capability"}, {ErrMissingDependency, "missing_library"}, {errRights, "entitlements"},
	} {
		if errors.Is(err, v.err) {
			code = v.code
			break
		}
	}
	p.Blockers = append(p.Blockers, PlanStep{Action: code, Path: name, Reason: err.Error()})
}

func (a *archive) requireBundles(info Info, ids []string) error {
	for _, id := range ids {
		if !ValidBundleID(id) {
			return fmt.Errorf("必需组件标识无效 %q", id)
		}
		if !slices.ContainsFunc(info.Binaries, func(b Binary) bool { return b.BundleID == id && path.Dir(b.Path)+"/" != a.root }) {
			return fmt.Errorf("必需组件 %s 缺失或与目标设备不兼容，已停止裁剪", id)
		}
	}
	return nil
}

func (i Info) Compatibility(d Device) CompatibilityPlan {
	return i.buildPlan(d, nil, false)
}

func (i Info) buildPlan(d Device, removed map[string]string, forceSign bool) CompatibilityPlan {
	p := CompatibilityPlan{Weak: slices.Clone(i.MissingWeakLibraries)}
	slices.Sort(p.Weak)
	for _, name := range slices.Sorted(maps.Keys(removed)) {
		p.Repairs = append(p.Repairs, PlanStep{Action: "strip_extension", Path: name, Reason: removed[name]})
	}
	byTarget := map[string]Binary{}
	sign := forceSign || len(removed) > 0
	for _, b := range i.Binaries {
		name := b.Path
		if b.BundleID != "" {
			name = path.Dir(name) + "/"
		}
		byTarget[name] = b
		unknown, err := b.check(d)
		if err != nil {
			p.block(b.Path, err)
		}
		p.Unknown = append(p.Unknown, unknown...)
		for _, s := range b.Slices {
			if !s.CodeSigned || len(s.restrictedKeys) > 0 {
				sign = true
			}
		}
	}
	slices.Sort(p.Unknown)
	p.Unknown = slices.Compact(p.Unknown)
	if !sign {
		return p
	}
	order := signingOrder(slices.Sorted(maps.Keys(byTarget)))
	for _, target := range order {
		b := byTarget[target]
		for _, s := range b.Slices {
			if s.rightsErr != nil {
				p.block(b.Path, fmt.Errorf("%w (%s): %v", errRights, s.Arch, s.rightsErr))
			} else if len(s.restrictedKeys) > 0 {
				p.Repairs = append(p.Repairs, PlanStep{Action: "trim_entitlements", Path: b.Path, Arch: s.Arch, Keys: slices.Clone(s.restrictedKeys)})
			}
		}
	}
	for _, target := range order {
		p.Repairs = append(p.Repairs, PlanStep{Action: "sign", Path: target})
	}
	return p
}

// PlanFile simulates a rebuild on the already-open source. It never invokes
// the signer. Incompatible extensions may be omitted only under the caller's
// policy. Invalid container structure and cancellation remain hard errors.
func PlanFile(ctx context.Context, f *os.File, opts Options) (Info, CompatibilityPlan, error) {
	stat, err := f.Stat()
	if err != nil {
		return Info{}, CompatibilityPlan{}, err
	}
	if !stat.Mode().IsRegular() {
		return Info{}, CompatibilityPlan{}, errors.New("IPA 必须是普通文件")
	}
	a, err := openArchive(ctx, f, stat.Size())
	if err != nil {
		return Info{}, CompatibilityPlan{}, err
	}
	var diagnostics CompatibilityPlan
	a.preview = &diagnostics
	info, err := a.scan(ctx, opts)
	info.File = filepath.Base(f.Name())
	if ctx.Err() != nil {
		return info, CompatibilityPlan{}, ctx.Err()
	}
	if err != nil {
		diagnostics.block(a.root, err)
	}
	if err := a.requireBundles(info, opts.RequiredBundles); err != nil {
		diagnostics.Blockers = append(diagnostics.Blockers, PlanStep{Action: "required_bundle", Reason: err.Error()})
	}
	plan := info.buildPlan(opts.Device, a.remove, opts.Signer != "")
	plan.Blockers = append(diagnostics.Blockers, plan.Blockers...)
	if len(plan.Blockers) != 0 {
		plan.Repairs = nil
	}
	return info, plan, nil
}
