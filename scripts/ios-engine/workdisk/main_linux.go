// Command workdisk exports a private, resumable raw view of a stopped Linux
// development VM. QEMU owns the qcow2 metadata and all copy-on-write I/O.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/filelock"
)

type sourceID struct {
	Path            string
	Device, Inode   uint64
	Bytes, ChangeNS int64
}

var stateNames = []string{
	"nvram.bin", "SEPStorage", "ecid", "cid", "OpenAVB.bin", "OpenSEP.bin",
	"gfx-res", "gfx-res.3x", "config.plist",
}

func identify(dir string) (sourceID, error) {
	path := filepath.Join(dir, "Disk.img")
	info, err := os.Lstat(path)
	if err != nil {
		return sourceID{}, err
	}
	if info.Size() <= 0 || info.Size()%512 != 0 {
		return sourceID{}, errors.New("invalid raw image size")
	}
	if err := engine.CheckRawInstallStorage(dir, info.Size()); err != nil {
		return sourceID{}, err
	}
	st := info.Sys().(*syscall.Stat_t)
	return sourceID{path, uint64(st.Dev), st.Ino, info.Size(), st.Ctim.Nano()}, nil
}

func copyState(ctx context.Context, src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 64<<20 {
		return fmt.Errorf("invalid VM state file: %s", src)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(out, in, info.Size())
	return errors.Join(err, ctx.Err(), out.Sync(), out.Close())
}

func prepare(ctx context.Context, id sourceID, work string, resume bool) error {
	marker := filepath.Join(work, "source.json")
	layer := filepath.Join(work, "changes.qcow2")
	target := filepath.Join(work, "vm")
	if resume {
		paths := []string{marker, layer}
		for _, name := range stateNames {
			paths = append(paths, filepath.Join(target, name))
		}
		for _, path := range paths {
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Sys().(*syscall.Stat_t).Nlink != 1 {
				return fmt.Errorf("missing or shared work file: %s", path)
			}
			if path == marker && info.Size() > 16384 {
				return errors.New("invalid source identity file")
			}
		}
		data, err := os.ReadFile(marker)
		var saved sourceID
		if err != nil || json.Unmarshal(data, &saved) != nil || saved != id {
			return errors.New("base disk was changed or replaced; refusing to reuse the layer")
		}
		return ctx.Err()
	}
	if err := os.Mkdir(work, 0700); err != nil {
		return err
	}
	prepared := false
	defer func() {
		if !prepared {
			os.RemoveAll(work)
		}
	}()
	if err := os.Mkdir(target, 0700); err != nil {
		return err
	}
	src := filepath.Dir(id.Path)
	for _, name := range stateNames {
		if err := copyState(ctx, filepath.Join(src, name), filepath.Join(target, name)); err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(ctx, "qemu-img", "create", "-q", "-f", "qcow2", "-F", "raw", "-b", id.Path, layer)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("create work layer: %w: %s", err, output)
	}
	data, err := json.Marshal(id)
	if err != nil {
		return err
	}
	if err := os.WriteFile(marker, data, 0600); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	prepared = true
	return nil
}

func run(ctx context.Context, source, work string, resume bool, ready func(string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(source) || !filepath.IsAbs(work) || strings.ContainsAny(source+work, ",\r\n") {
		return errors.New("use absolute VM and work paths without commas or newlines")
	}
	src, err := filepath.EvalSymlinks(source)
	if err != nil {
		return err
	}
	work = filepath.Clean(work)
	parent, err := filepath.EvalSymlinks(filepath.Dir(work))
	if err != nil {
		return err
	}
	work = filepath.Join(parent, filepath.Base(work))
	if strings.ContainsAny(src+work, ",\r\n") {
		return errors.New("resolved paths must not contain commas or newlines")
	}
	if src == "/" || work == "/" || work == src || strings.HasPrefix(work, src+"/") || strings.HasPrefix(src, work+"/") {
		return errors.New("keep the work directory separate from the source VM")
	}
	if resume {
		info, err := os.Lstat(work)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return errors.New("resume requires a private work directory")
		}
		info, err = os.Lstat(filepath.Join(work, "vm"))
		if err != nil || !info.IsDir() {
			return errors.New("invalid working VM directory")
		}
	}
	owner, err := filelock.Acquire(filepath.Join(src, ".sinapis-owner.lock"))
	if err != nil {
		return err
	}
	defer owner.Close()
	id, err := identify(src)
	if err != nil {
		return err
	}
	if err := prepare(ctx, id, work, resume); err != nil {
		return err
	}
	return export(ctx, id, work, owner, ready)
}

func main() {
	vm := flag.String("vm", "", "stopped source VM directory")
	work := flag.String("work", "", "private working directory outside the VM")
	resume := flag.Bool("resume", false, "reopen an existing work layer")
	flag.Parse()
	// Let a broken readiness pipe return EPIPE so export can unmount cleanly.
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, *vm, *work, *resume, func(path string) error {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"disk": path})
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
