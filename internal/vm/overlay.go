package vm

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
)

const overlayName = "Disk.qcow2"

// CheckRawBackedOverlay admits only the direct, private write layer of a
// restored raw disk. Resolve the backing name before asking QEMU to follow it.
func CheckRawBackedOverlay(ctx context.Context, dir, runtimeDir string, size int64) (string, error) {
	base, err := FindDiskBase(dir)
	if err != nil {
		return "", err
	}
	if base.Format != "raw" || base.VirtualBytes != size || size <= 0 || size > 2048<<30 || size%4096 != 0 {
		return "", errors.New("invalid raw backing disk size or format")
	}
	if _, err := backingFile(filepath.Join(dir, base.Name)); err != nil {
		return "", err
	}
	if _, err := os.Lstat(filepath.Join(dir, CloneBase)); !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("refusing to patch a clone chain")
	}
	name := filepath.Join(dir, overlayName)
	if err := regularCloneFile(name); err != nil {
		return "", err
	}
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var h [104]byte
	if _, err := io.ReadFull(f, h[:]); err != nil {
		return "", err
	}
	be := binary.BigEndian
	bits := be.Uint32(h[20:])
	off := be.Uint64(h[8:])
	if string(h[:4]) != "QFI\xfb" || be.Uint32(h[4:]) != 3 || bits < 12 || bits > 21 ||
		off < 104 || off > (1<<bits)-uint64(len(base.Name)) || be.Uint32(h[16:]) != uint32(len(base.Name)) ||
		be.Uint64(h[24:]) != uint64(size) || be.Uint32(h[32:]) != 0 || be.Uint32(h[60:]) != 0 ||
		be.Uint64(h[72:]) != 0 || be.Uint32(h[96:]) != 4 {
		return "", errors.New("expected clean qcow2 v3 with standard L2 entries and 16-bit refcounts")
	}
	parent := make([]byte, len(base.Name))
	if _, err := f.ReadAt(parent, int64(off)); err != nil || string(parent) != base.Name {
		return "", errors.New("overlay must reference the adjacent Disk.img")
	}
	tool, err := FindQEMUImg(runtimeDir, "", runtime.GOOS)
	if err != nil {
		return "", err
	}
	tool, err = filepath.Abs(tool)
	if err != nil {
		return "", err
	}
	_, err = inspectPrivateLayer(ctx, dir, tool, overlayName, base)
	return tool, err
}

type diskExtent struct {
	end, offset int64
	file        *os.File // nil for explicit zeroes or holes
}

// OverlayView reads the guest-visible address space, never stale clusters in
// either physical file. Its caller holds the stopped device lock until Close.
type OverlayView struct {
	dir, tool string
	size      int64
	files     [2]*os.File
	original  [2]os.FileInfo
	extents   []diskExtent
}

func OpenOverlayView(ctx context.Context, dir, runtimeDir string, size int64) (*OverlayView, error) {
	tool, err := CheckRawBackedOverlay(ctx, dir, runtimeDir, size)
	if err != nil {
		return nil, err
	}
	v := &OverlayView{dir: dir, tool: tool, size: size}
	for i, name := range []string{overlayName, "Disk.img"} {
		v.files[i], err = os.Open(filepath.Join(dir, name))
		if err == nil {
			v.original[i], err = v.files[i].Stat()
		}
		if err != nil {
			v.Close()
			return nil, err
		}
	}
	if err := v.loadMap(ctx); err != nil {
		v.Close()
		return nil, err
	}
	return v, nil
}

func (v *OverlayView) Close() {
	for _, f := range v.files {
		if f != nil {
			f.Close()
		}
	}
}

type imageExtent struct {
	Start, Length int64
	Depth         int
	Data, Zero    bool
	Compressed    bool
	Offset        *int64
}

func visitOverlayMap(ctx context.Context, dir, tool string, size int64, maxDepth int, visit func(imageExtent) error) error {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(child, tool, "map", "--output=json", "-f", "qcow2", overlayName)
	hideProcessWindow(cmd)
	cmd.Dir = dir
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	err = decodeOverlayMap(json.NewDecoder(out), size, maxDepth, visit)
	if err != nil {
		cancel()
	}
	return errors.Join(err, cmd.Wait(), ctx.Err())
}

func decodeOverlayMap(dec *json.Decoder, size int64, maxDepth int, visit func(imageExtent) error) error {
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return errors.New("missing qcow2 extent map")
	}
	var end int64
	for count := 0; dec.More(); count++ {
		var e imageExtent
		if err := dec.Decode(&e); err != nil {
			return err
		}
		if count >= 1<<20 || e.Start != end || e.Length <= 0 || e.Length > size-end || e.Depth < 0 || e.Depth > maxDepth {
			return errors.New("invalid or excessive qcow2 extent map")
		}
		end += e.Length
		if err := visit(e); err != nil {
			return err
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim(']') || end != size {
		return errors.New("incomplete qcow2 extent map")
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected data after qcow2 extent map")
	}
	return nil
}

func (v *OverlayView) loadMap(ctx context.Context) error {
	v.extents = nil
	return visitOverlayMap(ctx, v.dir, v.tool, v.size, 1, func(e imageExtent) error {
		extent := diskExtent{end: e.Start + e.Length}
		if !e.Zero {
			// Compressed clusters do not expose a linear host offset.
			if !e.Data || e.Compressed || e.Offset == nil || *e.Offset < 0 || *e.Offset > v.original[e.Depth].Size()-e.Length {
				return fmt.Errorf("unsupported non-linear qcow2 extent at %d", e.Start)
			}
			extent.file, extent.offset = v.files[e.Depth], *e.Offset-e.Start
		}
		v.extents = append(v.extents, extent)
		return nil
	})
}

func (v *OverlayView) index(off int64) int {
	return sort.Search(len(v.extents), func(i int) bool { return v.extents[i].end > off })
}

func (v *OverlayView) NextData(off int64) (int64, error) {
	for _, e := range v.extents[v.index(off):] {
		if e.file != nil {
			return off, nil
		}
		off = e.end
	}
	return 0, io.EOF
}

func (v *OverlayView) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative disk offset")
	}
	n := 0
	for _, e := range v.extents[v.index(off):] {
		part := p[n : n+int(min(int64(len(p)-n), e.end-off))]
		if e.file == nil {
			clear(part)
		} else if got, err := e.file.ReadAt(part, off+e.offset); err != nil {
			return n + got, err
		}
		n += len(part)
		if n == len(p) {
			return n, nil
		}
		off = e.end
	}
	return n, io.EOF
}

// BlockPatch is a journal record in guest bytes, never a host file offset.
type BlockPatch struct {
	Offset        int64
	Before, After []byte
}

func (v *OverlayView) Apply(ctx context.Context, patches []BlockPatch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(patches) > 512 {
		return errors.New("excessive offline block patch count")
	}
	var dirty []BlockPatch
	var block [4096]byte
	for i, p := range patches {
		if p.Offset%4096 != 0 || len(p.Before) != len(block) || len(p.After) != len(block) || (i > 0 && p.Offset <= patches[i-1].Offset) {
			return errors.New("invalid or unordered offline block patch")
		}
		if _, err := v.ReadAt(block[:], p.Offset); err != nil {
			return err
		}
		if bytes.Equal(block[:], p.After) {
			continue
		}
		if !bytes.Equal(block[:], p.Before) {
			return fmt.Errorf("overlay changed at %d", p.Offset)
		}
		dirty = append(dirty, p)
	}
	if len(dirty) == 0 {
		return nil
	}
	f, err := os.CreateTemp(v.dir, ".delta-*.qcow2")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := errors.Join(writeDelta(f, v.size, dirty), f.Close()); err != nil {
		return err
	}
	tmp := filepath.Base(f.Name())
	if _, err := inspectPrivateLayer(ctx, v.dir, v.tool, tmp, DiskBase{overlayName, "qcow2", v.size}); err != nil {
		return err
	}
	for i, f := range v.files {
		info, err := os.Lstat(f.Name())
		old := v.original[i]
		if err != nil || !os.SameFile(info, old) || info.Size() != old.Size() || !info.ModTime().Equal(old.ModTime()) {
			return errors.New("disk changed during offline transaction")
		}
	}
	if err := CheckPrivateDisk(v.files[0].Name()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Never kill a running metadata update on client cancellation. Pin the
	// destination explicitly; QEMU owns all changes to the existing tables.
	commit := context.WithoutCancel(ctx)
	_, writeErr := imageCommand(commit, v.dir, v.tool, "commit", "-q", "-d", "-f", "qcow2", "-b", overlayName, tmp)
	_, checkErr := imageCommand(commit, v.dir, v.tool, "check", "-q", "-f", "qcow2", overlayName)
	if err := errors.Join(writeErr, checkErr); err != nil {
		return err
	}
	v.original[0], err = v.files[0].Stat()
	if err != nil {
		return err
	}
	if err := v.loadMap(commit); err != nil {
		return err
	}
	for _, p := range patches {
		if _, err := v.ReadAt(block[:], p.Offset); err != nil || !bytes.Equal(block[:], p.After) {
			return fmt.Errorf("qcow2 patch verification failed at %d", p.Offset)
		}
	}
	return ctx.Err()
}
