package nativeios

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

// BindInstall is called with the preparation task lock held. It only extends
// the pinned input record; restore receipts and completed steps remain intact.
func (d Driver) BindInstall(ctx context.Context, r provision.Record, inputPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id, err := hex.DecodeString(r.Task.ID)
	if err != nil || len(id) != 16 || strings.ToLower(r.Task.ID) != r.Task.ID || !absolute(d.Root) || !absolute(inputPath) || !absolute(r.Request.Directory) {
		return errors.New("invalid guest installation task or input path")
	}
	if r.Request.System != "ios" || r.Request.Engine != uiapi.NativeIOSEngine {
		return errors.New("guest installation inputs require a native iOS preparation task")
	}
	install := -1
	for i, step := range r.Task.Steps {
		if step.ID == "install" {
			install = i
			break
		}
		if step.State != "completed" {
			return errors.New("guest installation inputs require all restore steps to be completed")
		}
	}
	if install < 0 || r.Task.Steps[install].State == "completed" || r.Task.Steps[install].State == "skipped" {
		return errors.New("task is not waiting for guest installation")
	}
	for _, step := range r.Task.Steps[install+1:] {
		if step.State != "waiting" {
			return errors.New("guest installation inputs cannot change after first boot begins")
		}
	}
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	path := filepath.Join(work, "inputs.json")
	original, err := readSmall(path, 1<<20)
	if err != nil {
		return err
	}
	var inputs Inputs
	if err := readJSON(path, &inputs); err != nil {
		return err
	}
	if err := inputs.validate(); err != nil {
		return err
	}
	if !matchesSelection(inputs, r) {
		return errors.New("pinned inputs do not match this task")
	}
	owner, err := filelock.Acquire(filepath.Join(r.Request.Directory, ".sinapis-owner.lock"))
	if err != nil {
		return err
	}
	defer owner.Close()
	bundle, overlay, err := d.completedRestore(ctx, r, work, inputs)
	if err != nil {
		return err
	}
	var candidate InstallInputs
	if err := readJSON(inputPath, &candidate); err != nil {
		return err
	}
	if err := candidate.validate(); err != nil {
		return err
	}
	if inputs.GuestInstall != nil && *inputs.GuestInstall != candidate {
		return errors.New("guest installation inputs are already bound to different paths")
	}
	wasBound := inputs.GuestInstall != nil
	inputs.GuestInstall = &candidate
	_, pin, _, _, err := inspectInstall(ctx, work, inputs)
	if err != nil {
		return err
	}
	var saved installPin
	if err := readJSON(filepath.Join(work, "install-inputs.json"), &saved); err == nil {
		if saved != pin {
			return errors.New("guest installation checkpoint has different inputs")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var receipt installReceipt
	if err := readJSON(filepath.Join(work, "install.json"), &receipt); err == nil {
		if !wasBound || receipt.TaskID != r.Task.ID || receipt.ECID != bundle.ECID || receipt.Pin != pin || receipt.Overlay != overlay {
			return errors.New("guest installation receipt belongs to different inputs")
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if inputs.GuestInstallPin != nil {
		return nil
	}
	inputs.GuestInstallPin = &pin
	current, err := readSmall(path, 1<<20)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, original) {
		return errors.New("task inputs changed during installation binding")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := backupInstallInputs(filepath.Join(work, "inputs.before-guest-install.json"), original); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return writeJSON(path, inputs)
}

func backupInstallInputs(name string, data []byte) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		saved, err := readSmall(name, 1<<20)
		if err != nil {
			return err
		}
		if !bytes.Equal(saved, data) {
			return errors.New("saved task input backup differs from current inputs")
		}
		return nil
	}
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	err = errors.Join(writeErr, f.Sync(), f.Close())
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}
