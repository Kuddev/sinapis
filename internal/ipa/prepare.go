package ipa

import (
	"archive/zip"
	"context"
	"errors"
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
	tmp, err := os.CreateTemp(filepath.Dir(output), ".ipa-*.partial")
	if err != nil {
		return result, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	dst := InstallArchive{file: tmp}
	if err := dst.build(ctx, src, opts); err != nil {
		return result, err
	}
	if err := tmp.Sync(); err != nil {
		return result, err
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
	dst.Prepared.Output = output
	return dst.Prepared, nil
}

// InstallArchive holds the verified readback and its original file handle.
// The caller must close it after the last upload, including any retries.
type InstallArchive struct {
	Prepared   Prepared
	App        Info
	file       *os.File
	privateDir string
}

func (a *InstallArchive) ReadAt(p []byte, off int64) (int, error) {
	return a.file.ReadAt(p, off)
}

func (a *InstallArchive) Close() error {
	if a.privateDir == "" {
		return nil
	}
	dir := a.privateDir
	a.privateDir = ""
	return errors.Join(a.file.Close(), os.RemoveAll(dir))
}

// PrepareForInstall produces a private, disposable upload. Only exported
// archives need a durable sync and a link to a persistent destination.
func PrepareForInstall(ctx context.Context, src *os.File, opts Options) (*InstallArchive, error) {
	if opts.Signer == "" {
		return nil, errors.New("临时安装副本需要指定签名器")
	}
	dir, err := os.MkdirTemp("", "sinapis-install-")
	if err != nil {
		return nil, err
	}
	tmp, err := os.OpenFile(filepath.Join(dir, "prepared.ipa"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	dst := &InstallArchive{file: tmp, privateDir: dir}
	if err := dst.build(ctx, src, opts); err != nil {
		return nil, errors.Join(err, dst.Close())
	}
	dst.App.File = "prepared.ipa"
	return dst, nil
}

func (dst *InstallArchive) build(ctx context.Context, src *os.File, opts Options) error {
	tmp := dst.file
	stat, err := src.Stat()
	if err != nil {
		return err
	}
	if !stat.Mode().IsRegular() {
		return errors.New("IPA 必须是普通文件")
	}
	a, err := openArchive(ctx, src, stat.Size())
	if err != nil {
		return err
	}
	before, err := a.scan(ctx, opts)
	if err != nil {
		return err
	}
	if err := a.requireBundles(before, opts.RequiredBundles); err != nil {
		return err
	}
	plan := before.buildPlan(opts.Device, a.remove, opts.Signer != "")
	var root *os.Root
	if opts.Signer != "" {
		dir, err := os.MkdirTemp(filepath.Dir(tmp.Name()), ".ipa-sign-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		root, err = os.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer root.Close()
	} else if len(a.remove) == 0 {
		return errors.New("没有符合条件的可移除扩展，源文件未改变")
	}
	zw := zip.NewWriter(tmp)
	var signed *signedTree
	buf := make([]byte, 128<<10)
	if root != nil {
		signed, err = a.sign(ctx, root, opts.Signer, before, zw, buf)
		if err != nil {
			return err
		}
		if err := signed.write(ctx, zw, buf); err != nil {
			return err
		}
	} else if err := a.copyMembers(ctx, zw, nil, buf); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	size, err := tmp.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	outputArchive, err := openArchive(ctx, tmp, size)
	if err != nil {
		return err
	}
	info, err := outputArchive.scan(ctx, Options{Device: opts.Device})
	if err != nil {
		return err
	}
	if signed != nil {
		if err := signed.verify(ctx, info, outputArchive, buf); err != nil {
			return err
		}
	}
	result := Prepared{Removed: a.remove, RequiresResigning: signed == nil, AdHocSigned: signed != nil}
	if signed != nil {
		result.Entitlements = signed.changes
		plan.Applied, plan.Repairs = plan.Repairs, nil
	} else {
		plan.Applied = plan.Repairs[:len(a.remove)]
		plan.Repairs = plan.Repairs[len(a.remove):]
	}
	result.Plan = plan
	dst.Prepared, dst.App = result, info
	return ctx.Err()
}

func (a *archive) removed(name string) bool {
	if len(a.remove) == 0 || !strings.HasPrefix(name, a.root) {
		return false
	}
	_, rest, ok := strings.Cut(name[len(a.root):], "/")
	if !ok {
		return false
	}
	_, tail, ok := strings.Cut(rest, "/")
	if !ok {
		return false
	}
	_, ok = a.remove[name[:len(name)-len(tail)]]
	return ok
}
