package ipa

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var ErrMissingDependency = errors.New("IPA 缺少必需的动态库")

type libraryLoad struct {
	name string
	weak bool
}

// lc_str offsets are relative to the start of this load command. Never
// accept a terminator in the next command or an offset into the header.
func commandPath(cmd uint32, data []byte, order binary.ByteOrder) (string, error) {
	minimum := uint32(24) // dylib_command
	if cmd == lcRpath {
		minimum = 12
	}
	invalid := errors.New("Mach-O 动态库或 LC_RPATH 路径无效")
	if len(data) < int(minimum) {
		return "", invalid
	}
	off := order.Uint32(data[8:])
	if off < minimum || off >= uint32(len(data)) {
		return "", invalid
	}
	n := bytes.IndexByte(data[off:], 0)
	if n < 1 || n > 4096 {
		return "", invalid
	}
	raw := data[off:][:n]
	if !utf8.Valid(raw) || bytes.ContainsAny(raw, "\r\n") {
		return "", invalid
	}
	return norm.NFC.String(string(raw)), nil
}

// Limit retained strings across the whole IPA, including unused fat slices.
type libraryBudget struct{ names, bytes, searches int }

func (b *libraryBudget) add(slices []Slice) error {
	for _, s := range slices {
		b.names += len(s.loads) + len(s.rpaths)
		for _, r := range s.rpaths {
			b.bytes += len(r)
		}
		for _, l := range s.loads {
			b.bytes += len(l.name)
		}
	}
	if b.names > 65536 || b.bytes > maxLoadCommandBytes {
		return errors.New("IPA 动态库路径总量超出检查上限")
	}
	return nil
}

type libraryGraph struct {
	libs   map[string]Slice
	loaded map[string]bool
	weak   []string
	*libraryBudget
}

type libraryWalk struct {
	*libraryGraph
	exeDir string
	seen   map[string]bool
}

// Each extension is a separate process. A library shared by two executables
// must be checked against both executable directories and run-path stacks.
func (i *Info) checkLibraries(ctx context.Context, d Device, budget *libraryBudget) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	i.MissingWeakLibraries = nil
	g := &libraryGraph{libs: make(map[string]Slice), loaded: make(map[string]bool), libraryBudget: budget}
	roots := make(map[string]Slice)
	var executables, libraries []string
	for _, b := range i.Binaries {
		name := b.Path
		dir := path.Dir(name)
		if b.BundleID != "" && !strings.HasSuffix(dir, ".framework") {
			roots[dir] = b.deviceSlice(d)
			executables = append(executables, name)
		} else {
			g.libs[norm.NFC.String(name)] = b.deviceSlice(d)
			libraries = append(libraries, name)
		}
	}
	for _, exe := range executables {
		w := libraryWalk{g, norm.NFC.String(path.Dir(exe)), make(map[string]bool)}
		s := roots[path.Dir(exe)]
		if err := w.visit(ctx, norm.NFC.String(exe), s, nil); err != nil {
			return exe, err
		}
	}
	// Also inspect embedded libraries loaded dynamically, without inventing
	// a run path from an unrelated app extension.
	for _, name := range libraries {
		key := norm.NFC.String(name)
		if g.loaded[key] {
			continue
		}
		dir := path.Dir(name)
		for dir != "." && dir != "/" {
			if s, ok := roots[dir]; ok {
				w := libraryWalk{g, norm.NFC.String(dir), make(map[string]bool)}
				if err := w.spend(len(s.rpaths)); err != nil {
					return "", err
				}
				if err := w.visit(ctx, key, g.libs[key], w.paths(nil, w.exeDir, s)); err != nil {
					return name, err
				}
				break
			}
			dir = path.Dir(dir)
		}
	}
	i.MissingWeakLibraries = g.weak
	return "", ctx.Err()
}

func (w libraryWalk) expand(name, loader string) string {
	token, tail, _ := strings.Cut(name, "/")
	switch token {
	case "@loader_path":
		return path.Join(loader, tail)
	case "@executable_path":
		return path.Join(w.exeDir, tail)
	}
	return ""
}

// Expand LC_RPATH at its declaring loader. Search child paths first and
// preserve declaration order within a single image.
func (w libraryWalk) paths(stack []string, loader string, s Slice) []string {
	for i := len(s.rpaths) - 1; i >= 0; i-- {
		raw := s.rpaths[i]
		if dir := w.expand(raw, loader); dir != "" {
			stack = append(stack, dir)
		} else if raw == "/usr/lib/swift" {
			stack = append(stack, raw)
		}
	}
	return stack
}

// Bound repeated searches across processes and extension filtering retries.
func (b *libraryBudget) spend(n int) error {
	b.searches += n
	if b.searches > 1<<18 {
		return errors.New("IPA 动态库搜索次数超出检查上限")
	}
	return nil
}

func (w libraryWalk) visit(ctx context.Context, name string, s Slice, inherited []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w.seen[name] {
		return nil
	}
	if err := w.spend(1 + len(s.rpaths) + len(s.loads)); err != nil {
		return err
	}
	w.seen[name], w.loaded[name] = true, true
	loader := path.Dir(name)
	stack := w.paths(inherited, loader, s)
	for _, dep := range s.loads {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := w.follow(ctx, name, s.Arch, dep, stack); err != nil {
			return err
		}
	}
	return nil
}

func (w libraryWalk) follow(ctx context.Context, name, arch string, dep libraryLoad, stack []string) error {
	var tried []string
	if tail, ok := strings.CutPrefix(dep.name, "@rpath/"); ok {
		for j := len(stack) - 1; j >= 0; j-- {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := w.spend(1); err != nil {
				return err
			}
			candidate := path.Join(stack[j], tail)
			// Swift runtime libraries can be supplied by the shared cache.
			if strings.HasPrefix(candidate, "/usr/lib/swift/libswift") && strings.HasSuffix(candidate, ".dylib") {
				return nil
			}
			if child, ok := w.libs[candidate]; ok {
				return w.visit(ctx, candidate, child, stack)
			}
			if len(tried) < 4 {
				tried = append(tried, candidate)
			}
		}
		if len(tried) == 0 {
			tried = append(tried, "无可用的 LC_RPATH")
		}
	} else {
		candidate := w.expand(dep.name, path.Dir(name))
		if candidate == "" {
			return nil
		}
		if child, ok := w.libs[candidate]; ok {
			return w.visit(ctx, candidate, child, stack)
		}
		tried = append(tried, candidate)
	}
	detail := fmt.Sprintf("%s (%s) 引用 %s，查找位置 %s", name, arch, dep.name, strings.Join(tried, "、"))
	if !dep.weak {
		return fmt.Errorf("%w：%s", ErrMissingDependency, detail)
	}
	if len(w.weak) < 8 {
		w.weak = append(w.weak, detail)
	}
	return nil
}
