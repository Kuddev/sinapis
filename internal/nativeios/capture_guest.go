package nativeios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/filelock"
)

type GuestCapture struct {
	Originals string            `json:"originals"`
	Build     string            `json:"build"`
	Links     map[string]string `json:"cryptex_links"`
	Hashes    map[string]string `json:"sha256"`
	Bytes     int64             `json:"bytes"`
}

// CaptureGuestOriginals collects only the stock inputs used by guest preparation.
// The returned directory can be passed directly to PrepareGuest.
func CaptureGuestOriginals(ctx context.Context, vm, parent, helper string) (GuestCapture, error) {
	if !absolute(helper) {
		return GuestCapture{}, errors.New("capture requires an absolute APFS helper path")
	}
	return captureGuestOriginals(ctx, vm, parent, defaultAPFSOpener(helper))
}

func captureGuestOriginals(ctx context.Context, vm, parent string, open OfflineAPFSOpener) (GuestCapture, error) {
	var empty GuestCapture
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if !absolute(vm) || !absolute(parent) {
		return empty, errors.New("capture requires an absolute VM and output directory")
	}
	vm, err := filepath.EvalSymlinks(vm)
	if err != nil {
		return empty, err
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return empty, err
	}
	if rel, err := filepath.Rel(vm, parent); err == nil && filepath.IsLocal(rel) {
		return empty, errors.New("capture output must be outside the VM")
	}
	disk := filepath.Join(vm, "Disk.img")
	info, err := os.Lstat(disk)
	if err != nil || !info.Mode().IsRegular() {
		return empty, errors.New("capture requires a regular Disk.img")
	}
	lock, err := filelock.Acquire(filepath.Join(vm, ".sinapis-owner.lock"))
	if err != nil {
		return empty, err
	}
	defer lock.Close()
	pins := cryptex23G90()
	vols, err := DiscoverOfflineVolumes(ctx, disk, InstallPayload{Version: pins.Version, Build: pins.Build}, open, 8)
	if err != nil {
		return empty, err
	}
	preboot, ok := vols.Volumes["/mnt6"]
	if !ok {
		return empty, errors.New("capture requires a restored Preboot volume")
	}
	stage, err := os.MkdirTemp(parent, "guest-originals-")
	if err != nil {
		return empty, err
	}
	done := false
	defer func() {
		if !done {
			_ = os.RemoveAll(stage)
		}
	}()
	result := GuestCapture{Originals: stage, Build: pins.Build, Links: map[string]string{}, Hashes: map[string]string{}}
	for _, index := range []uint32{vols.Volumes["/mnt1"], preboot} {
		v, err := open(ctx, disk, false, vols.Partition, index)
		if err != nil {
			return empty, err
		}
		err = result.captureVolume(ctx, v, index == preboot)
		if err := errors.Join(err, v.Close()); err != nil {
			return empty, err
		}
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	after, err := os.Lstat(disk)
	if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return empty, errors.New("restored disk changed during capture")
	}
	if err := writeJSON(filepath.Join(stage, "capture.json"), result); err != nil {
		return empty, err
	}
	done = true
	return result, nil
}

func (r *GuestCapture) captureVolume(ctx context.Context, v OfflineAPFSVolume, preboot bool) error {
	if preboot {
		var active bytes.Buffer
		if _, err := v.ReadFile(ctx, "/active", &active, 128); err != nil {
			return fmt.Errorf("read active Preboot identifier: %w", err)
		}
		id := strings.TrimRight(active.String(), "\r\n")
		// The 23G90 active directory is named by a SHA-384 digest.
		if _, err := hex.DecodeString(id); err != nil || len(id) != 96 {
			return errors.New("invalid active Preboot directory")
		}
		return r.captureFile(ctx, v, "mnt6", "/"+id+"/usr/standalone/firmware/devicetree.img4")
	}
	for _, name := range []string{"/System/Library/CoreServices/SystemVersion.plist", "/sbin/launchd",
		"/System/Library/xpc/launchd.plist", "/usr/libexec/seputil", "/usr/libexec/launchd_cache_loader", "/usr/libexec/mobileactivationd"} {
		if err := r.captureFile(ctx, v, "mnt1", name); err != nil {
			return err
		}
	}
	for _, kind := range []string{"App", "OS"} {
		target, err := v.Readlink(ctx, "/System/Cryptexes/"+kind)
		if err != nil {
			return fmt.Errorf("read %s Cryptex link: %w", kind, err)
		}
		if target != "../../private/preboot/Cryptexes/"+kind {
			return fmt.Errorf("unexpected %s Cryptex link in restored system", kind)
		}
		r.Links[kind] = target
	}
	return nil
}

func (r *GuestCapture) captureFile(ctx context.Context, v OfflineAPFSVolume, mount, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := v.Stat(ctx, name)
	if err != nil {
		return fmt.Errorf("capture %s: %w", name, err)
	}
	if info.Mode&0170000 != 0100000 || info.Size == 0 || info.Size > 32<<20 {
		return fmt.Errorf("invalid original file %s", name)
	}
	rel := mount + name
	dst := filepath.Join(r.Originals, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	n, readErr := v.ReadFile(ctx, name, io.MultiWriter(out, hash), int64(info.Size))
	if err := errors.Join(readErr, out.Sync(), out.Close()); err != nil {
		return fmt.Errorf("capture %s: %w", name, err)
	}
	if n != int64(info.Size) {
		return fmt.Errorf("capture %s: %w", name, io.ErrUnexpectedEOF)
	}
	r.Hashes[rel] = hex.EncodeToString(hash.Sum(nil))
	r.Bytes += n
	return nil
}
