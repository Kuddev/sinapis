package iosbuild

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNativeRestoreArgumentBoundary(t *testing.T) {
	root := t.TempDir()
	helper := filepath.Join(root, "helper")
	os.WriteFile(helper, []byte("fixture"), 0600)
	os.WriteFile(filepath.Join(root, "BuildManifest.plist"), []byte("fixture"), 0600)
	o := RestoreOptions{Helper: helper, RestoreDir: root, CacheDir: filepath.Join(root, "cache"), ECID: 0x1234, VUSB: "127.0.0.1:1234", USBMux: "127.0.0.1:2345"}
	cmd, err := RestoreCommand(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(cmd.Args, "\n")
	if !strings.Contains(args, "--ecid\n1234") || cmd.Path != helper {
		t.Fatal(args)
	}
	o.BootRamdisk = true
	boot, err := RestoreCommand(context.Background(), o)
	if err != nil || boot.Args[len(boot.Args)-1] != "--boot-ramdisk" {
		t.Fatal("ramdisk boot was not selected", err)
	}
	o.SHSHOnly = true
	if _, err := RestoreCommand(context.Background(), o); err == nil {
		t.Fatal("conflicting ticket and ramdisk operations accepted")
	}
	o.SHSHOnly = false
	o.VUSB = "0.0.0.0:1234"
	if _, err = RestoreCommand(context.Background(), o); err == nil {
		t.Fatal("public restore endpoint accepted")
	}
	o.VUSB = "127.0.0.1:1234"
	o.Ticket = "relative"
	if _, err = RestoreCommand(context.Background(), o); err == nil {
		t.Fatal("relative ticket accepted")
	}
}
func TestNativeRestoreProcessReportsProgressFailureAndCancellation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture compiled on Unix; Windows helper runs in native restore CI")
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	root := t.TempDir()
	source := filepath.Join(root, "helper.c")
	helper := filepath.Join(root, "helper")
	code := `#include <stdio.h>
#include <string.h>
#include <unistd.h>
int main(int argc,char **argv){
 for(int i=1;i<argc;i++)if(strcmp(argv[i],"--shsh-only")==0){sleep(30);return 0;}
 puts("restore fixture log");puts("SINAPIS_PROGRESS 2 0.5");return 7;
}`
	os.WriteFile(source, []byte(code), 0600)
	if data, err := exec.Command(cc, source, "-o", helper).CombinedOutput(); err != nil {
		t.Fatal(string(data), err)
	}
	os.WriteFile(filepath.Join(root, "BuildManifest.plist"), []byte("fixture"), 0600)
	o := RestoreOptions{Helper: helper, RestoreDir: root, CacheDir: filepath.Join(root, "cache"), ECID: 1, VUSB: "127.0.0.1:1", USBMux: "127.0.0.1:2"}
	var events []RestoreProgress
	err = RunRestore(context.Background(), o, func(p RestoreProgress) { events = append(events, p) })
	if err == nil || len(events) != 2 || events[1].Fraction != .5 || events[1].Step != 2 {
		t.Fatal(events, err)
	}
	o.SHSHOnly = true
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err = RunRestore(ctx, o, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
