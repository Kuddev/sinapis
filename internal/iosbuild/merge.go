package iosbuild

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
)

// MergeRestoreTree operates on a dedicated extracted iPhone staging directory.
// Original BuildManifest/Restore plists are retained, making a failed merge
// repeatable. The caller owns the staging directory and publishes it only after
// firmware patching; this function does not mark a VM restorable or bootable.
func MergeRestoreTree(ctx context.Context, iphoneDirectory, cloudDirectory string, progress func(string)) (HybridManifests, error) {
	var result HybridManifests
	phone, err := os.OpenRoot(iphoneDirectory)
	if err != nil {
		return result, err
	}
	defer phone.Close()
	cloud, err := os.OpenRoot(cloudDirectory)
	if err != nil {
		return result, err
	}
	defer cloud.Close()
	original := func(root *os.Root, name string, backup bool) ([]byte, error) {
		readName := name
		if backup {
			if _, err := root.Lstat("iPhone-" + name); err == nil {
				readName = "iPhone-" + name
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
		file, err := root.Open(readName)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, maxManifestBytes+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxManifestBytes {
			return nil, errors.New("恢复 plist 大小超限")
		}
		return data, nil
	}
	phoneBuild, err := original(phone, "BuildManifest.plist", true)
	if err != nil {
		return result, err
	}
	phoneRestore, err := original(phone, "Restore.plist", true)
	if err != nil {
		return result, err
	}
	cloudBuild, err := original(cloud, "BuildManifest.plist", false)
	if err != nil {
		return result, err
	}
	cloudRestore, err := original(cloud, "Restore.plist", false)
	if err != nil {
		return result, err
	}
	result, err = GenerateHybridManifests(phoneBuild, cloudBuild, phoneRestore, cloudRestore)
	if err != nil {
		return result, err
	}
	for name, data := range map[string][]byte{"iPhone-BuildManifest.plist": phoneBuild, "iPhone-Restore.plist": phoneRestore} {
		if _, err := phone.Lstat(name); errors.Is(err, os.ErrNotExist) {
			if err := phone.WriteFile(name, data, 0600); err != nil {
				return HybridManifests{}, err
			}
		} else if err != nil {
			return HybridManifests{}, err
		}
	}
	copyFile := func(source *os.Root, sourceName, target string, overwrite bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := safeArchiveName(sourceName); err != nil {
			return err
		}
		if err := safeArchiveName(target); err != nil {
			return err
		}
		info, err := source.Lstat(sourceName)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("固件组件不是普通文件：%s", sourceName)
		}
		if _, err := phone.Lstat(target); err == nil && !overwrite {
			return nil
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := phone.MkdirAll(path.Dir(target), 0700); err != nil {
			return err
		}
		in, err := source.Open(sourceName)
		if err != nil {
			return err
		}
		defer in.Close()
		temp := target + ".sinapis-merge-" + rand.Text()
		out, err := phone.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer phone.Remove(temp)
		_, copyErr := io.CopyBuffer(out, &contextReader{ctx: ctx, r: in}, make([]byte, 64<<10))
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if err := phone.Rename(temp, target); err != nil {
			return err
		}
		if progress != nil {
			progress(target)
		}
		return nil
	}
	var copiedEntries int
	var copyDirectory func(string, int) error
	copyDirectory = func(directory string, depth int) error {
		if depth > 32 {
			return errors.New("固件目录深度超限")
		}
		if err := safeArchiveName(directory); err != nil {
			return err
		}
		entries, err := fs.ReadDir(cloud.FS(), directory)
		if err != nil {
			return err
		}
		if err := phone.MkdirAll(directory, 0700); err != nil {
			return err
		}
		for _, entry := range entries {
			copiedEntries++
			if copiedEntries > 65536 {
				return errors.New("固件组件数超限")
			}
			name := path.Join(directory, entry.Name())
			if entry.IsDir() {
				if err := copyDirectory(name, depth+1); err != nil {
					return err
				}
			} else if err := copyFile(cloud, name, name, true); err != nil {
				return err
			}
		}
		return nil
	}
	for _, dir := range []string{"Firmware/agx", "Firmware/all_flash", "Firmware/ane", "Firmware/dfu", "Firmware/pmp"} {
		if err := copyDirectory(dir, 0); err != nil {
			return HybridManifests{}, err
		}
	}
	for _, group := range []struct {
		directory      string
		prefix, suffix string
		overwrite      bool
	}{{".", "kernelcache.", "", true}, {"Firmware", "", ".im4p", true}, {".", "", ".dmg", false}, {"Firmware", "", ".dmg.trustcache", false}} {
		entries, err := fs.ReadDir(cloud.FS(), group.directory)
		if err != nil {
			return HybridManifests{}, err
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			match := group.prefix != "" && len(name) >= len(group.prefix) && name[:len(group.prefix)] == group.prefix || group.suffix != "" && len(name) >= len(group.suffix) && name[len(name)-len(group.suffix):] == group.suffix
			if !match {
				continue
			}
			filename := path.Join(group.directory, name)
			if err := copyFile(cloud, filename, filename, group.overwrite); err != nil {
				return HybridManifests{}, err
			}
		}
	}
	if err := copyFile(phone, result.GuestDeviceTreeSource, "Firmware/all_flash/DeviceTree.vphone600ap.guest.im4p", true); err != nil {
		return HybridManifests{}, err
	}
	for name, data := range map[string][]byte{"BuildManifest.plist": result.BuildManifest, "Restore.plist": result.Restore} {
		if err := ctx.Err(); err != nil {
			return HybridManifests{}, err
		}
		temp := name + ".sinapis-merge-part"
		if err := phone.WriteFile(temp, data, 0600); err != nil {
			return HybridManifests{}, err
		}
		if err := phone.Rename(temp, name); err != nil {
			return HybridManifests{}, err
		}
	}
	return result, nil
}
