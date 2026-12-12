package nativeios

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/vm"
)

func (d Driver) cloneTemplate(ctx context.Context, r provision.Record) error {
	req := r.Request
	if err := checkEngine(req.Runtime); err != nil {
		return err
	}
	// Only the task checkpoint and boot receipt live in the data directory.
	// The VM's private allocation is checked under the template lock.
	if err := host.RequireDiskBytes(d.Root, 16<<20); err != nil {
		return err
	}
	if _, err := os.Lstat(req.Directory); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(req.Directory), 0700); err != nil {
			return err
		}
		if _, err := vm.CloneTemplate(ctx, req.Path, req.Directory, r.Task.ID, int64(req.Resources.DiskGiB)<<30, vm.SnapshotOptions{RuntimeDir: req.Runtime}); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	_, err := templateBundle(r)
	return err
}

// A clone has its own provenance, not a firmware restore or install receipt.
// Retry also works after the source template directory has been removed.
func templateBundle(r provision.Record) (iosbuild.Bundle, error) {
	req := r.Request
	var empty iosbuild.Bundle
	if err := vm.CheckTemplateClone(req.Directory, r.Task.ID, int64(req.Resources.DiskGiB)<<30); err != nil {
		return empty, err
	}
	raw, err := readSmall(filepath.Join(req.Directory, "ecid"), 128)
	if err != nil {
		return empty, err
	}
	ecid, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 0, 64)
	if err != nil || ecid == 0 {
		return empty, errors.New("模板设备 ECID 无效")
	}
	return iosbuild.Bundle{TaskID: r.Task.ID, Directory: req.Directory, ECID: ecid, Model: req.Model,
		CPUs: req.Resources.CPUs, MemoryGiB: req.Resources.MemoryGiB, DiskGiB: req.Resources.DiskGiB,
		DisplayHz: engine.DefaultDisplayHz, CID: req.GuestCID}, nil
}
