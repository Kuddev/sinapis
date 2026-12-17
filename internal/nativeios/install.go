package nativeios

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"golang.org/x/crypto/ssh"
	"howett.net/plist"
)

type InstallInputs struct {
	RestoreDirectory string `json:"restore_directory"`
	HostKeyFile      string `json:"host_key_file"`
	PasswordFile     string `json:"password_file"`
	PayloadManifest  string `json:"payload_manifest"`
}

type InstallPayload struct {
	Schema      int                  `json:"schema"`
	Model       string               `json:"model"`
	Version     string               `json:"version"`
	Build       string               `json:"build"`
	Files       []iosbuild.GuestFile `json:"files"`
	Aliases     []GuestAlias         `json:"aliases,omitempty"`
	Directories []GuestDirectory     `json:"directories,omitempty"`
}

type GuestAlias struct {
	Path           string `json:"path"`
	Target         string `json:"target"`
	PreviousTarget string `json:"previous_target,omitempty"`
}

type GuestDirectory struct {
	Path                 string `json:"path"`
	ReplaceSymlinkTarget string `json:"replace_symlink_target,omitempty"`
}

type installPin struct {
	RestoreSHA256  string
	ManifestSHA256 string
	HostKeySHA256  string
}

type installReceipt struct {
	TaskID             string
	ECID               uint64
	Pin                installPin
	Overlay            bool `json:",omitempty"`
	GuestFilesVerified bool
	RamdiskStopped     bool
	BootPrepared       bool
}

func (p InstallInputs) validate() error {
	for _, name := range []string{p.RestoreDirectory, p.HostKeyFile, p.PasswordFile, p.PayloadManifest} {
		if !absolute(name) {
			return errors.New("ramdisk and CFW input paths must be absolute")
		}
	}
	return nil
}

func readSmall(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("guest install metadata exceeds its size limit")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = errors.New("guest install metadata grew beyond its limit")
	}
	return data, err
}

func inspectInstall(ctx context.Context, work string, inputs Inputs) (InstallPayload, installPin, ssh.PublicKey, string, error) {
	var payload InstallPayload
	var pin installPin
	p := inputs.GuestInstall
	if p == nil {
		return payload, pin, nil, "", waiting("需要已准备的 SSH 恢复树、CFW 文件清单和 ramdisk SSH 凭据路径")
	}
	if err := p.validate(); err != nil {
		return payload, pin, nil, "", err
	}
	artifacts := InstallArtifacts{
		TaskDirectory: work, PayloadManifest: p.PayloadManifest,
		RestoreDirectory: p.RestoreDirectory, APFSHelper: inputs.APFSHelper,
	}
	payload, report, err := artifacts.verify(ctx, &inputs)
	if err != nil {
		return payload, pin, nil, "", err
	}
	pin.ManifestSHA256, pin.RestoreSHA256 = report.ManifestSHA256, report.RestoreSHA256
	keyData, err := readSmall(p.HostKeyFile, 16<<10)
	if err != nil {
		return payload, pin, nil, "", err
	}
	key, _, _, rest, err := ssh.ParseAuthorizedKey(keyData)
	if err != nil || len(strings.TrimSpace(string(rest))) != 0 {
		return payload, pin, nil, "", errors.New("ramdisk requires one pinned SSH public host key")
	}
	pin.HostKeySHA256 = ssh.FingerprintSHA256(key)
	password, err := readSmall(p.PasswordFile, 4096)
	if err != nil {
		return payload, pin, nil, "", err
	}
	secret := strings.TrimRight(string(password), "\r\n")
	if secret == "" || strings.ContainsAny(secret, "\x00\r\n") {
		return payload, pin, nil, "", errors.New("ramdisk password file is invalid")
	}
	if inputs.GuestInstallPin != nil && *inputs.GuestInstallPin != pin {
		return payload, pin, nil, "", errors.New("ramdisk or CFW inputs changed since they were bound to the task")
	}
	return payload, pin, key, secret, nil
}

func loadInstall(ctx context.Context, work string, inputs Inputs) (InstallPayload, installPin, ssh.PublicKey, string, error) {
	payload, pin, key, secret, err := inspectInstall(ctx, work, inputs)
	if err != nil {
		return payload, pin, key, secret, err
	}
	var saved installPin
	name := filepath.Join(work, "install-inputs.json")
	if err := readJSON(name, &saved); err == nil {
		if saved != pin {
			return payload, pin, nil, "", errors.New("ramdisk or CFW inputs changed since the installation checkpoint")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err = writeJSON(name, pin); err != nil {
			return payload, pin, nil, "", err
		}
	} else {
		return payload, pin, nil, "", err
	}
	return payload, pin, key, secret, nil
}

func (d Driver) install(ctx context.Context, r provision.Record, work string, inputs Inputs, progress func(string, int64, int64)) error {
	var emitMu sync.Mutex
	publish := progress
	progress = func(s string, n, total int64) { emitMu.Lock(); defer emitMu.Unlock(); publish(s, n, total) }
	// The first qemu-img check must also see a stopped disk. Release the
	// lock before verifying payload sources; recheck under the recovery lock.
	owner, err := filelock.Acquire(filepath.Join(r.Request.Directory, ".sinapis-owner.lock"))
	if err != nil {
		return err
	}
	bundle, overlay, err := d.completedRestore(ctx, r, work, inputs)
	if err = errors.Join(err, owner.Close()); err != nil {
		return err
	}
	payload, pin, key, password, err := loadInstall(ctx, work, inputs)
	if err != nil {
		return err
	}
	var receipt installReceipt
	name := filepath.Join(work, "install.json")
	if err = readJSON(name, &receipt); err == nil {
		if receipt.TaskID != r.Task.ID || receipt.ECID != bundle.ECID || receipt.Pin != pin || receipt.Overlay != overlay {
			return errors.New("guest install receipt belongs to different inputs")
		}
		if (receipt.BootPrepared || receipt.RamdiskStopped) && !receipt.GuestFilesVerified {
			return errors.New("guest boot preparation requires verified files")
		}
		if receipt.BootPrepared {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else {
		receipt = installReceipt{TaskID: r.Task.ID, ECID: bundle.ECID, Pin: pin, Overlay: overlay}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	if receipt.RamdiskStopped {
		// Reopening APFS in a ramdisk could change blocks in an interrupted
		// snapshot journal. Finish the offline work under the same disk lock.
		owner, err := filelock.Acquire(filepath.Join(bundle.Directory, ".sinapis-owner.lock"))
		if err != nil {
			return err
		}
		defer owner.Close()
		if err := checkOfflineInstall(ctx, bundle, inputs.Runtime); err != nil {
			return err
		}
		progress("沿用已停止的 SSH ramdisk，继续根快照与 NVRAM 准备", 0, 0)
		return finishGuestInstall(ctx, bundle, work, inputs.Runtime, &receipt)
	}
	// The APFS helper accepts raw files only. A thin layer must receive all
	// guest file writes via the ramdisk's merged block device.
	if !overlay && !receipt.GuestFilesVerified && (inputs.APFSHelper != "" || d.OfflineAPFS != nil) {
		opener := d.OfflineAPFS
		if opener == nil {
			opener = defaultAPFSOpener(inputs.APFSHelper)
		}
		diskPath := filepath.Join(bundle.Directory, "Disk.img")
		owner, lockErr := filelock.Acquire(filepath.Join(bundle.Directory, ".sinapis-owner.lock"))
		if lockErr == nil {
			if err := checkOfflineInstall(ctx, bundle, inputs.Runtime); err != nil {
				owner.Close()
				return err
			}
			if err := receipt.prepareStorage(ctx, bundle, inputs.Runtime); err != nil {
				owner.Close()
				return err
			}
			vols, discErr := DiscoverOfflineVolumes(ctx, diskPath, payload, opener, 8)
			if discErr == nil {
				progress("检测到兼容的离线 APFS 卷，开始直写客体文件", 0, 0)
				written, writeErr := InstallPayloadOffline(ctx, diskPath, filepath.Dir(inputs.GuestInstall.PayloadManifest), inputs.APFSHelper, payload, vols, opener, progress)
				if writeErr == nil {
					receipt.GuestFilesVerified = true
					if saveErr := writeJSON(name, receipt); saveErr != nil {
						owner.Close()
						return saveErr
					}
					progress(fmt.Sprintf("离线 APFS 直写完成（%d 字节已校验），跳过大文件 SFTP 上传", written), written, written)
				} else {
					progress(fmt.Sprintf("离线 APFS 直写失败（%v），自动回退 32 窗口 SFTP 流水线", writeErr), 0, 0)
				}
			} else {
				progress(fmt.Sprintf("离线 APFS 不可用（%v），自动回退 32 窗口 SFTP 流水线", discErr), 0, 0)
			}
			owner.Close()
		}
	}
	if _, err := iosbuild.RestoreCommand(ctx, iosbuild.RestoreOptions{Helper: inputs.RestoreHelper, RestoreDir: inputs.GuestInstall.RestoreDirectory, CacheDir: filepath.Join(work, "ramdisk-cache"), ECID: bundle.ECID, VUSB: "127.0.0.1:1", USBMux: "127.0.0.1:2", BootRamdisk: true}); err != nil {
		return err
	}
	recovery := d.Recovery
	if recovery == nil {
		recovery = daemon.RunRecovery
	}
	spec := vm.Spec{Name: r.Request.Name, Engine: uiapi.NativeIOSEngine, System: "ios", Version: inputs.Version, Model: inputs.Model, Directory: bundle.Directory, Runtime: inputs.Runtime, CID: bundle.CID, CPUs: bundle.CPUs, MemoryGiB: bundle.MemoryGiB, DiskGiB: bundle.DiskGiB, DisplayHz: bundle.DisplayHz}
	options := daemon.RecoveryOptions{Spec: spec, LogPath: filepath.Join(work, "ramdisk-engine.log"), Prepare: func(ctx context.Context) error {
		if err := receipt.prepareStorage(ctx, bundle, inputs.Runtime); err != nil {
			return err
		}
		// Persist the selected layer before the first write, even if recovery
		// exits before it can verify the guest files.
		if err := writeJSON(name, receipt); err != nil {
			return err
		}
		return setBootNVRAM(ctx, bundle.Directory, false, 0)
	}, Finish: func(ctx context.Context) error {
		progress("已卸载客体卷，正在准备正常启动的根快照与 NVRAM", 0, 0)
		return finishGuestInstall(ctx, bundle, work, inputs.Runtime, &receipt)
	}}
	err = recovery(ctx, options, func(ctx context.Context, endpoint string) error {
		transport, err := iosbuild.NewRestoreTransport(ctx, endpoint)
		if err != nil {
			return err
		}
		defer transport.Close()
		ready, stop := context.WithTimeout(ctx, 3*time.Minute)
		err = transport.WaitRecovery(ready, bundle.ECID)
		stop()
		if err != nil {
			return err
		}
		return withRamdiskBoot(ctx, func(ctx context.Context) error {
			return iosbuild.RunRestore(ctx, iosbuild.RestoreOptions{Helper: inputs.RestoreHelper, RestoreDir: inputs.GuestInstall.RestoreDirectory, CacheDir: filepath.Join(work, "ramdisk-cache"), ECID: bundle.ECID, VUSB: transport.VUSB, USBMux: transport.USBMux, BootRamdisk: true}, func(p iosbuild.RestoreProgress) {
				if p.Log != "" {
					progress(p.Log, 0, 0)
				}
			})
		}, func(ctx context.Context, stopBoot context.CancelFunc) error {
			progress("启动 SSH ramdisk，等待客体认证", 0, 0)
			sshCtx, stopSSH := context.WithTimeout(ctx, 30*time.Minute)
			defer stopSSH()
			var client *iosbuild.RamdiskSSH
			var last error
			for client == nil {
				attempt, stop := context.WithTimeout(sshCtx, 30*time.Second)
				client, last = iosbuild.ConnectRamdiskSSH(ctx, iosbuild.RamdiskSSHOptions{ECID: bundle.ECID, HostKey: key, Password: password, Dial: func(context.Context) (net.Conn, error) { return transport.DialGuest(attempt, bundle.ECID, 22) }})
				stop()
				if client != nil {
					break
				}
				// 恢复助手退出时会取消认证，保留各次错误才能区分 USB 等待与 SSH 握手失败。
				progress(fmt.Sprintf("等待 SSH ramdisk 认证：%v", last), 0, 0)
				timer := time.NewTimer(2 * time.Second)
				select {
				case <-sshCtx.Done():
					timer.Stop()
					return errors.Join(sshCtx.Err(), last)
				case <-timer.C:
				}
			}
			defer client.Close()
			// The SSH image launches Dropbear instead of RestoreOS. Authenticated
			// SSH establishes this stage even if the boot helper is still waiting.
			stopBoot()
			if output, err := client.Run(ctx, "/usr/bin/id", "-u"); err != nil || strings.TrimSpace(string(output)) != "0" {
				return errors.New("ramdisk did not authenticate as root")
			}
			progress("SSH ramdisk 已认证，挂载恢复卷", 0, 0)
			if _, err := client.Run(ctx, "/bin/bash", "-c", mountGuestVolumes); err != nil {
				return err
			}
			fs, err := client.OpenSFTP(ctx)
			if err != nil {
				return err
			}
			defer fs.Close()
			versionData, err := iosbuild.ReadGuestBytes(ctx, fs, "/mnt1/System/Library/CoreServices/SystemVersion.plist", 1<<20)
			if err != nil {
				return err
			}
			var version struct{ ProductVersion, ProductBuildVersion string }
			if _, err := plist.Unmarshal(versionData, &version); err != nil {
				return err
			}
			if version.ProductVersion != payload.Version || version.ProductBuildVersion != payload.Build {
				return errors.New("mounted System version/build differs from the prepared CFW payload")
			}
			for _, directory := range payload.Directories {
				info, err := fs.Stat(ctx, directory.Path)
				if err == nil && info.Mode&0170000 == 0120000 {
					target, err := fs.Readlink(ctx, directory.Path)
					if err != nil {
						return err
					}
					if directory.ReplaceSymlinkTarget == "" || target != directory.ReplaceSymlinkTarget {
						return errors.New("guest directory alias differs from the prepared payload")
					}
					if err := fs.Remove(ctx, directory.Path); err != nil {
						return err
					}
				} else if err != nil {
					var status *iosbuild.SFTPError
					if !errors.As(err, &status) || status.Code != 2 {
						return err
					}
				}
				if err := iosbuild.EnsureGuestDirectory(ctx, fs, directory.Path); err != nil {
					return err
				}
			}
			if receipt.GuestFilesVerified {
				// InstallGuestFiles 在返回前已 sync，回执还绑定任务、ECID 和清单摘要；
				// 卸载中断只需重放下面的别名与 gigalocker，避免重复读回数 GB 文件。
				progress("沿用已同步并验证的全部客体文件，继续安装收尾", 0, 0)
			} else {
				sources, err := openPayloadSources(ctx, filepath.Dir(inputs.GuestInstall.PayloadManifest), payload, inputs.APFSHelper)
				if err != nil {
					return err
				}
				uploadErr := sources.Install(ctx, payload.Files, fs, client, func(line string) { progress(line, 0, 0) })
				if err := errors.Join(uploadErr, sources.Close()); err != nil {
					return err
				}
			}
			for _, alias := range payload.Aliases {
				if parent := path.Dir(alias.Path); parent != "/mnt1" {
					if err := iosbuild.EnsureGuestDirectory(ctx, fs, parent); err != nil {
						return err
					}
				}
				info, err := fs.Stat(ctx, alias.Path)
				exists := err == nil
				if err == nil {
					if info.Mode&0170000 != 0120000 {
						return errors.New("CFW library alias path is occupied by a non-symlink")
					}
					target, err := fs.Readlink(ctx, alias.Path)
					if err != nil {
						return err
					}
					if target == alias.Target {
						continue
					}
					if alias.PreviousTarget == "" || target != alias.PreviousTarget {
						return errors.New("CFW library alias points to a different target")
					}
				} else {
					var status *iosbuild.SFTPError
					if !errors.As(err, &status) || status.Code != 2 {
						return err
					}
				}
				temporary := alias.Path + ".sinapis-alias.partial"
				if info, err := fs.Stat(ctx, temporary); err == nil {
					if info.Mode&0170000 != 0120000 {
						return errors.New("guest alias staging path is occupied")
					}
					if err = fs.Remove(ctx, temporary); err != nil {
						return err
					}
				} else {
					var status *iosbuild.SFTPError
					if !errors.As(err, &status) || status.Code != 2 {
						return err
					}
				}
				if _, err := client.Run(ctx, "/bin/ln", "-s", alias.Target, temporary); err != nil {
					return err
				}
				if err := fs.Rename(ctx, temporary, alias.Path, exists); err != nil {
					return err
				}
			}
			entries, err := fs.ReadDir(ctx, "/mnt7")
			if err != nil {
				return err
			}
			var gigalocker string
			for _, entry := range entries {
				if !strings.HasSuffix(entry.Name, ".gl") {
					continue
				}
				if entry.Mode&0170000 != 0100000 {
					return errors.New("gigalocker is not a regular guest file")
				}
				if entry.Name == "AA.gl" {
					continue
				}
				if gigalocker != "" {
					return errors.New("multiple gigalockers require explicit selection")
				}
				gigalocker = entry.Name
			}
			if gigalocker != "" {
				if err := fs.Rename(ctx, "/mnt7/"+gigalocker, "/mnt7/AA.gl", true); err != nil {
					return err
				}
			}
			receipt.GuestFilesVerified = true
			if err := writeJSON(name, receipt); err != nil {
				return err
			}
			// xART 仍由 SEP 使用；沿用固定上游只卸载 Data、Preboot、System 的顺序，
			// 最后 sync，并由 RunRecovery 确认 QEMU 正常退出后才离线切换根快照。
			progress("客体文件已全部校验，正在同步并卸载 Data、Preboot、System", 0, 0)
			if output, err := client.Run(ctx, "/bin/bash", "-c", "set -e; /bin/sync; /sbin/umount /mnt2; /sbin/umount /mnt6; /sbin/umount /mnt1; /bin/sync"); err != nil {
				return fmt.Errorf("unmount guest volumes: %w; %s", err, strings.TrimSpace(string(output)))
			}
			return nil
		})
	})
	if err != nil {
		return fmt.Errorf("native guest installation: %w", err)
	}
	progress("客体 CFW 文件已校验安装，正常启动磁盘已准备", 0, 0)
	return nil
}

// These offline writers reacquire the owner lock after payload verification.
// A different library may have run the VM in between. Leave any marker for
// the next supervised engine exit, even after successful journal replay.
func checkOfflineInstall(ctx context.Context, bundle iosbuild.Bundle, runtimeDir string) error {
	spec := vm.Spec{Engine: uiapi.NativeIOSEngine, System: "ios", Directory: bundle.Directory, Runtime: runtimeDir}
	if _, err := vm.CheckInterruptedRun(ctx, spec); err != nil {
		return fmt.Errorf("上次运行中断，磁盘检查未通过，已停止离线安装：%w", err)
	}
	return nil
}

func (receipt installReceipt) prepareStorage(ctx context.Context, bundle iosbuild.Bundle, runtimeDir string) error {
	overlay, err := engine.InstallStorage(ctx, bundle.Directory, runtimeDir, int64(bundle.DiskGiB)<<30)
	if err != nil {
		return err
	}
	if overlay != receipt.Overlay {
		return errors.New("installation disk layout has changed")
	}
	if overlay {
		return vm.RequireOverlay(bundle.Directory)
	}
	return nil
}

// Called after clean ramdisk shutdown or when replaying that checkpoint, with
// the VM disk lock held. Persist shutdown before either offline mutation.
func finishGuestInstall(ctx context.Context, bundle iosbuild.Bundle, work, runtimeDir string, receipt *installReceipt) error {
	if !receipt.GuestFilesVerified {
		return errors.New("guest boot preparation requires verified files")
	}
	if err := receipt.prepareStorage(ctx, bundle, runtimeDir); err != nil {
		return err
	}
	receipt.RamdiskStopped = true
	name := filepath.Join(work, "install.json")
	if err := writeJSON(name, receipt); err != nil {
		return err
	}
	disk := "Disk.img"
	if receipt.Overlay {
		disk = "Disk.qcow2"
	}
	if _, err := iosbuild.FlipRootSnapshotsWithRuntime(ctx, filepath.Join(bundle.Directory, disk), filepath.Join(work, "snapshot-flip.json"), runtimeDir); err != nil {
		return err
	}
	if err := setBootNVRAM(ctx, bundle.Directory, true, bundle.Scale); err != nil {
		return err
	}
	receipt.BootPrepared = true
	return writeJSON(name, receipt)
}

func setBootNVRAM(ctx context.Context, directory string, autoBoot bool, scale int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name := filepath.Join(directory, "nvram.bin")
	data, err := readSmall(name, 64<<20)
	if err != nil {
		return err
	}
	updated, _, err := iosbuild.ConfigureBootNVRAM(data, autoBoot)
	if err != nil {
		return err
	}
	if autoBoot {
		updated, _, err = iosbuild.ConfigureDisplayScaleNVRAM(updated, scale)
		if err != nil {
			return err
		}
	}
	file, err := os.CreateTemp(directory, ".nvram-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(updated)
	if err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	return replace(file.Name(), name)
}

// Mount by guest role discovery, restoring the original gigalocker name first.
const mountGuestVolumes = `set -e
x=
for n in 1 2 3 4 5 6 7; do
  t=$(/System/Library/Filesystems/apfs.fs/apfs.util -p /dev/disk1s$n 2>/dev/null || true)
  [ "$t" != xART ] || x=/dev/disk1s$n
done
[ -n "$x" ] || x=/dev/disk1s3
/sbin/mount_apfs "$x" /mnt7 2>/dev/null || /sbin/mount | /usr/bin/grep -q ' on /mnt7 '
if [ -f /mnt7/AA.gl ]; then
  out=$(/usr/libexec/seputil --gigalocker-init /mnt7 2>&1 || true)
  case "$out" in *"doesn't exist"*)
    want=${out#*Gigalocker file (}; want=${want%%)*}
    case "$want" in /mnt7/*.gl) /bin/mv /mnt7/AA.gl "$want";; *) exit 1;; esac
  ;; esac
fi
/usr/bin/mount_filesystems
/sbin/mount`
