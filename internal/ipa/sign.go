package ipa

import (
	"archive/zip"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const resourceSeal = "_CodeSignature/CodeResources"

type signedTree struct {
	expected map[string]map[int][32]byte
	changes  []EntitlementChange
	root     *os.Root
	binaries map[string]Binary
	bundles  map[string]bool
	outputs  map[string]os.FileMode
}

func (t *signedTree) staleSeal(name string) bool {
	dir, _, found := strings.Cut(name, "/_CodeSignature/")
	return found && t.bundles[dir]
}

func (t *signedTree) replaces(name string) bool {
	return t.outputs[name] != 0 || t.staleSeal(name)
}

// Libraries precede the extensions that can link them. Within either
// group, descendants must be signed before their enclosing bundle.
func signingOrder(targets []string) []string {
	order := slices.Clone(targets)
	rank := func(name string) int {
		switch {
		case strings.HasSuffix(name, ".dylib"):
			return 0
		case strings.HasSuffix(name, ".framework/"):
			return 1
		}
		return 2
	}
	slices.SortStableFunc(order, func(a, b string) int {
		if diff := cmp.Compare(rank(a), rank(b)); diff != 0 {
			return diff
		}
		return cmp.Compare(strings.Count(b, "/"), strings.Count(a, "/"))
	})
	return order
}

func (a *archive) sign(ctx context.Context, root *os.Root, signer string, before Info) (*signedTree, error) {
	if !filepath.IsAbs(signer) {
		return nil, errors.New("rcodesign 需要本地可执行文件的绝对路径")
	}
	if stat, err := os.Stat(signer); err != nil || !stat.Mode().IsRegular() {
		return nil, errors.New("找不到本地 rcodesign 可执行文件")
	}
	t := &signedTree{root: root, binaries: make(map[string]Binary), bundles: make(map[string]bool), outputs: make(map[string]os.FileMode)}
	targets := map[string]Binary{}
	for _, b := range before.Binaries {
		if a.removed(b.Path) {
			continue
		}
		t.binaries[b.Path] = b
		t.outputs[b.Path] = 0755
		if b.BundleID != "" {
			dir := path.Dir(b.Path)
			targets[dir+"/"] = b
			t.bundles[dir] = true
			t.outputs[dir+"/"+resourceSeal] = 0644
		} else {
			targets[b.Path] = b
		}
	}
	for _, f := range a.zip.File {
		if !strings.HasPrefix(f.Name, a.root) || a.removed(f.Name) || t.staleSeal(f.Name) {
			continue
		}
		if err := t.stage(ctx, f); err != nil {
			return nil, fmt.Errorf("准备签名文件 %s: %w", f.Name, err)
		}
	}
	order := signingOrder(a.targets)
	settings := make(map[string][]string)
	for _, target := range order {
		if a.removed(target) {
			continue
		}
		extra, err := t.entitlementArgs(targets[target])
		if err != nil {
			return nil, err
		}
		settings[target] = extra
	}
	for _, target := range order {
		extra, ok := settings[target]
		if !ok {
			continue
		}
		name := strings.TrimSuffix(target, "/")
		args := append([]string{"-C", "/dev/null", "sign", "--shallow", "--timestamp-url", "none"}, extra...)
		cmd := exec.CommandContext(ctx, signer, append(args, filepath.FromSlash(name))...)
		cmd.Dir = root.Name()
		cmd.Env = []string{"RAYON_NUM_THREADS=2", "TEMP=.", "TMP=.", "TMPDIR=."}
		cmd.WaitDelay = 2 * time.Second
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("rcodesign 签名 %s: %w", name, errors.Join(ctx.Err(), err))
		}
	}
	return t, nil
}

func (t *signedTree) stage(ctx context.Context, f *zip.File) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name, err := filepath.Localize(strings.TrimSuffix(f.Name, "/"))
	if err != nil {
		return err
	}
	if f.Mode().IsDir() {
		return t.root.MkdirAll(name, 0700)
	}
	if err := t.root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	in, err := f.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	mode := os.FileMode(0600)
	if t.outputs[f.Name] == 0755 {
		mode = 0700
	}
	out, err := t.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, contextReader{ctx, in})
	return errors.Join(err, out.Close())
}

func (t *signedTree) open(name string) (*os.File, error) {
	local, err := filepath.Localize(name)
	if err != nil {
		return nil, err
	}
	info, err := t.root.Lstat(local)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxExecutableBytes {
		return nil, fmt.Errorf("签名产物无效：%s", name)
	}
	return t.root.Open(local)
}

// Only replace known executables and regenerated resource seals. Arbitrary
// files created by a tool must never enter the output archive.
func (t *signedTree) write(ctx context.Context, zw *zip.Writer) error {
	for _, name := range slices.Sorted(maps.Keys(t.outputs)) {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(t.outputs[name])
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		f, err := t.open(name)
		if err != nil {
			return err
		}
		_, err = io.Copy(w, contextReader{ctx, f})
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}
