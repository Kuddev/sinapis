package daemon

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestNativeRAMIsInheritedAnonymousAndSealed(t *testing.T) {
	file, path, err := nativeRAM(1, "unused")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() != 1<<30 {
		t.Fatal(info, err)
	}
	seals, err := unix.FcntlInt(file.Fd(), unix.F_GET_SEALS, 0)
	want := unix.F_SEAL_GROW | unix.F_SEAL_SHRINK | unix.F_SEAL_SEAL
	if err != nil || seals&want != want {
		t.Fatal("RAM can be resized behind the renderer", seals, err)
	}
	if err := file.Truncate(4096); err == nil {
		t.Fatal("sealed RAM was truncated")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(executable, "-test.run=^TestNativeRAMChild$", "--", path)
	cmd.Env = append(os.Environ(), "SINAPIS_TEST_NATIVE_RAM=1")
	cmd.ExtraFiles = []*os.File{file}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	data := make([]byte, 8)
	if _, err := file.ReadAt(data, 0); err != nil || !bytes.Equal(data, []byte("same-ram")) {
		t.Fatal("child did not share the parent's memory", data, err)
	}
	for _, size := range []int{-1, 0, 129} {
		if file, _, err := nativeRAM(size, "unused"); err == nil || file != nil {
			t.Fatal("invalid memory size accepted", size, err)
		}
	}
}

func TestNativeRAMChild(t *testing.T) {
	if os.Getenv("SINAPIS_TEST_NATIVE_RAM") != "1" {
		return
	}
	path := os.Args[len(os.Args)-1]
	name, err := os.Readlink(path)
	if err != nil || !strings.HasPrefix(name, "/memfd:sinapis-guest-ram") {
		t.Fatal("inherited RAM is not anonymous", name, err)
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteAt([]byte("same-ram"), 0); err != nil {
		t.Fatal(err)
	}
}
