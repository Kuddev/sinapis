package ipa

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type Options struct {
	Device            Device
	RequiredBundles   []string // Bundle identifiers which must survive filtering.
	StripIncompatible bool
	StripWatch        bool
	Signer            string // Absolute path to a local rcodesign executable.
}

type Prepared struct {
	Plan              CompatibilityPlan   `json:"compatibility_plan"`
	Entitlements      []EntitlementChange `json:"entitlement_changes,omitempty"`
	Output            string              `json:"output"`
	Removed           map[string]string   `json:"removed"`
	RequiresResigning bool                `json:"requires_resigning"`
	AdHocSigned       bool                `json:"ad_hoc_signed,omitempty"`
}

func removableIssue(issue error) bool {
	return errors.Is(issue, ErrDeviceFamily) || errors.Is(issue, ErrPlatform) || errors.Is(issue, ErrUnsupportedArch) ||
		errors.Is(issue, ErrSimulatorBinary) || errors.Is(issue, ErrMinimumOS) ||
		errors.Is(issue, ErrCapability) || errors.Is(issue, ErrUnsigned) || errors.Is(issue, ErrMissingDependency)
}

func (a *archive) omit(target string, opts Options, issue error) bool {
	// Malformed or encrypted code always fails preflight, even inside an
	// optional subtree. Only remove a complete top-level companion bundle.
	if issue != nil && !removableIssue(issue) {
		return false
	}
	parts := strings.SplitN(strings.TrimPrefix(target, a.root), "/", 3)
	if len(parts) != 3 {
		return false
	}
	root := a.root + parts[0] + "/" + parts[1] + "/"
	if parts[0] == "Watch" && strings.HasSuffix(parts[1], ".app") && (opts.StripWatch || opts.StripIncompatible && issue != nil) {
		a.remove[root] = "WatchKit"
		if issue != nil {
			a.remove[root] = target + ": " + issue.Error()
		}
		return true
	}
	if opts.StripIncompatible && issue != nil && (parts[0] == "PlugIns" || parts[0] == "Extensions") && strings.HasSuffix(parts[1], ".appex") {
		a.remove[root] = target + ": " + issue.Error()
		return true
	}
	return false
}

// Prepare never edits the source. With a signer, stage and sign only the
// surviving app tree before publishing a new archive.
func Prepare(ctx context.Context, input, output string, opts Options) (Prepared, error) {
	src, err := os.Open(input)
	if err != nil {
		return Prepared{}, err
	}
	defer src.Close()
	return PrepareFile(ctx, src, output, opts)
}

// PrepareFile reuses the source descriptor inspected by the caller. It does
// not reopen a user-selected path or change the caller's file offset.
func PrepareFile(ctx context.Context, src *os.File, output string, opts Options) (Prepared, error) {
	var result Prepared
	if !opts.StripWatch && !opts.StripIncompatible && opts.Signer == "" {
		return result, errors.New("需要指定签名器或显式选择要移除的扩展类型")
	}
	if output == "" {
		return result, errors.New("需要新的 IPA 输出路径")
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		return result, errors.New("IPA 输出路径必须为新文件")
	}
	stat, err := src.Stat()
	if err != nil {
		return result, err
	}
	if !stat.Mode().IsRegular() {
		return result, errors.New("IPA 必须是普通文件")
	}
	a, err := openArchive(ctx, src, stat.Size())
	if err != nil {
		return result, err
	}
	before, err := a.scan(ctx, opts)
	if err != nil {
		return result, err
	}
	if err := a.requireBundles(before, opts.RequiredBundles); err != nil {
		return result, err
	}
	plan := before.buildPlan(opts.Device, a.remove, opts.Signer != "")
	var signed *signedTree
	if opts.Signer != "" {
		dir, err := os.MkdirTemp(filepath.Dir(output), ".ipa-sign-*")
		if err != nil {
			return result, err
		}
		defer os.RemoveAll(dir)
		root, err := os.OpenRoot(dir)
		if err != nil {
			return result, err
		}
		defer root.Close()
		signed, err = a.sign(ctx, root, opts.Signer, before)
		if err != nil {
			return result, err
		}
	} else if len(a.remove) == 0 {
		return result, errors.New("没有符合条件的可移除扩展，源文件未改变")
	}
	tmp, err := os.CreateTemp(filepath.Dir(output), ".ipa-*.partial")
	if err != nil {
		return result, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	zw := zip.NewWriter(tmp)
	for _, f := range a.zip.File {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if a.removed(f.Name) || strings.HasPrefix(f.Name, a.root+"_CodeSignature/") {
			continue
		}
		if signed != nil && signed.replaces(f.Name) {
			continue
		}
		if err := copyMember(ctx, zw, f); err != nil {
			return result, fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	if signed != nil {
		if err := signed.write(ctx, zw); err != nil {
			return result, err
		}
	}
	if err := errors.Join(zw.Close(), tmp.Sync()); err != nil {
		return result, err
	}
	size, err := tmp.Seek(0, io.SeekEnd)
	if err != nil {
		return result, err
	}
	outputArchive, err := openArchive(ctx, tmp, size)
	if err != nil {
		return result, err
	}
	info, err := outputArchive.scan(ctx, Options{Device: opts.Device})
	if err != nil {
		return result, err
	}
	if signed != nil {
		if err := signed.verify(ctx, info, outputArchive); err != nil {
			return result, err
		}
	}
	if err := tmp.Close(); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := os.Link(tmp.Name(), output); err != nil {
		return result, err
	}
	result = Prepared{Output: output, Removed: a.remove, RequiresResigning: signed == nil, AdHocSigned: signed != nil}
	if signed != nil {
		result.Entitlements = signed.changes
		plan.Applied, plan.Repairs = plan.Repairs, nil
	} else {
		plan.Applied = plan.Repairs[:len(a.remove)]
		plan.Repairs = plan.Repairs[len(a.remove):]
	}
	result.Plan = plan
	return result, nil
}

func (a *archive) removed(name string) bool {
	parts := strings.SplitN(strings.TrimPrefix(name, a.root), "/", 3)
	if len(parts) != 3 || !strings.HasPrefix(name, a.root) {
		return false
	}
	_, ok := a.remove[a.root+parts[0]+"/"+parts[1]+"/"]
	return ok
}

func copyMember(ctx context.Context, zw *zip.Writer, f *zip.File) error {
	h := &zip.FileHeader{Name: f.Name, Method: f.Method, Modified: f.Modified}
	h.SetMode(f.Mode())
	w, err := zw.CreateHeader(h)
	if err != nil {
		return err
	}
	if f.FileInfo().IsDir() {
		return nil
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(w, contextReader{ctx, r})
	return errors.Join(copyErr, r.Close())
}
