package nativeios

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The hybrid restore has two builds: the installed phone OS and the
// recovery environment. Match each input to its own task manifest.
func checkInstallFirmware(ctx context.Context, work, recovery string, payload InstallPayload) error {
	system := filepath.Join(work, "firmware", "iPhone_Restore")
	phone, err := inspectTreeManifest(system, "iPhone-BuildManifest.plist", payload.Model, "d47ap")
	if err != nil {
		return err
	}
	if phone.Version != payload.Version || phone.Build != payload.Build {
		return fmt.Errorf("安装清单与已恢复的 iPhone 系统不匹配：需要 %s / %s", phone.Version, phone.Build)
	}
	base, original, err := openRestoreRamdisk(system)
	if err != nil {
		return fmt.Errorf("系统恢复盘：%w", err)
	}
	defer original.Close()
	guest, candidate, err := openRestoreRamdisk(recovery)
	if err != nil {
		return fmt.Errorf("SSH 恢复盘：%w", err)
	}
	defer candidate.Close()
	if base.ProductVersion != guest.ProductVersion || base.ProductBuildVersion != guest.ProductBuildVersion {
		return fmt.Errorf("SSH 恢复环境版本不匹配：需要 %s / %s", base.ProductVersion, base.ProductBuildVersion)
	}
	a, err := original.Stat()
	if err != nil {
		return err
	}
	b, err := candidate.Stat()
	if err != nil {
		return err
	}
	if a.Size() == 0 || b.Size() == 0 {
		return errors.New("恢复盘不能为空")
	}
	if a.Size() != b.Size() {
		return nil
	}
	// A copied system tree can have unrelated changes. Compare the two
	// declared ramdisks, not directory paths or whole-tree digests.
	if !os.SameFile(a, b) {
		_, first, err := digestOpenFile(ctx, original)
		if err != nil {
			return err
		}
		_, second, err := digestOpenFile(ctx, candidate)
		if err != nil {
			return err
		}
		if first != second {
			return nil
		}
	}
	return errors.New("SSH 恢复盘与系统恢复盘相同，请提供独立的 SSH 恢复环境")
}

func openRestoreRamdisk(directory string) (treeManifest, *os.File, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return treeManifest{}, nil, err
	}
	defer root.Close()
	manifest, err := readTreeManifest(root, "BuildManifest.plist")
	if err != nil {
		return manifest, nil, err
	}
	const board = "vresearch101ap"
	if _, err := manifest.firmwareInfo("iPhone99,11", board); err != nil {
		return manifest, nil, err
	}
	var name string
	for _, identity := range manifest.BuildIdentities {
		if identity.Info.DeviceClass != board {
			continue
		}
		path := identity.Manifest.RestoreRamDisk.Info.Path
		if !fs.ValidPath(path) || path == "." || strings.ContainsAny(path, "\\:\r\n") || (name != "" && name != path) {
			return manifest, nil, errors.New("恢复清单中没有唯一有效的 RestoreRamDisk 路径")
		}
		name = path
	}
	f, err := openGuestOriginal(root, name)
	return manifest, f, err
}
