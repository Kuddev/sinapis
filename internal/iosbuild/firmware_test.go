package iosbuild

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func firmwareOptions(t *testing.T) FirmwareOptions {
	t.Helper()
	root := t.TempDir()
	helper := filepath.Join(root, "helper")
	if err := os.WriteFile(helper, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	vm := filepath.Join(root, "VM with spaces")
	restore := filepath.Join(vm, "iPhone17,3_26.6.2_23G90_Restore")
	if err := os.MkdirAll(restore, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(restore, "BuildManifest.plist"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	return FirmwareOptions{Helper: helper, VMDirectory: vm, RecordsPath: filepath.Join(root, "patch records.json")}
}

func TestFirmwareCommandUsesPreparedTree(t *testing.T) {
	o := firmwareOptions(t)
	cmd, err := FirmwareCommand(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{o.Helper, "patch-firmware", "--vm-directory", o.VMDirectory, "--preset", "standard", "--records-out", o.RecordsPath}
	if !reflect.DeepEqual(cmd.Args, want) || cmd.Path != o.Helper || cmd.Dir != o.VMDirectory {
		t.Fatalf("unexpected native invocation: %#v", cmd)
	}
	for _, change := range []struct {
		name string
		edit func(*FirmwareOptions)
	}{
		{"relative helper", func(o *FirmwareOptions) { o.Helper = "helper" }},
		{"relative VM", func(o *FirmwareOptions) { o.VMDirectory = "vm" }},
		{"relative records", func(o *FirmwareOptions) { o.RecordsPath = "records.json" }},
		{"unselected preset", func(o *FirmwareOptions) { o.Preset = "external.plist" }},
		{"missing helper", func(o *FirmwareOptions) { o.Helper += "-absent" }},
	} {
		t.Run(change.name, func(t *testing.T) {
			copy := o
			change.edit(&copy)
			if _, err := FirmwareCommand(context.Background(), copy); err == nil {
				t.Fatal("invalid firmware boundary accepted")
			}
		})
	}
	if err := os.WriteFile(o.RecordsPath, []byte("old receipt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := FirmwareCommand(context.Background(), o); err == nil {
		t.Fatal("existing records could be mistaken for the new operation")
	}
}

func TestFirmwareRejectsAmbiguousOrMissingRestoreTree(t *testing.T) {
	o := firmwareOptions(t)
	second := filepath.Join(o.VMDirectory, "OldRestore")
	if err := os.Mkdir(second, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := FirmwareCommand(context.Background(), o); err == nil {
		t.Fatal("multiple restore trees accepted")
	}
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(o.VMDirectory, "iPhone17,3_26.6.2_23G90_Restore", "BuildManifest.plist")); err != nil {
		t.Fatal(err)
	}
	if _, err := FirmwareCommand(context.Background(), o); err == nil {
		t.Fatal("missing prepared manifest accepted")
	}
}

func TestFirmwareProcessDrainsLogsAndPropagatesFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("native process fixture uses a Unix C compiler")
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	o := firmwareOptions(t)
	source := filepath.Join(filepath.Dir(o.Helper), "helper.c")
	code := `#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
int main(int argc, char **argv) {
 const char *mode = getenv("SINAPIS_FIRMWARE_FIXTURE");
 if (!mode) return 90;
 if (!strcmp(mode, "cancel")) { sleep(30); return 0; }
 if (!strcmp(mode, "long")) {
  for (int i=0; i<131072; i++) putchar('x');
  fflush(stdout); sleep(30); return 0;
 }
 for (int i=0; i<50000; i++) {
  fprintf(stdout,"out %d firmware component progress\n",i);
  fprintf(stderr,"err %d firmware component diagnostics\n",i);
 }
 fputs("last unterminated line",stdout);
 if (!strcmp(mode,"failure")) return 7;
 for (int i=1;i+1<argc;i++) if (!strcmp(argv[i],"--records-out")) {
  FILE *f=fopen(argv[i+1],"w"); if(!f) return 8;
  fputs("[]\n",f); fclose(f);
 }
 return 0;
}`
	if err := os.WriteFile(source, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	if data, err := exec.Command(cc, source, "-o", o.Helper).CombinedOutput(); err != nil {
		t.Fatal(string(data), err)
	}
	t.Run("drain both streams", func(t *testing.T) {
		t.Setenv("SINAPIS_FIRMWARE_FIXTURE", "success")
		defer os.Remove(o.RecordsPath)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		lines, sawFinal := 0, false
		if err := RunFirmware(ctx, o, func(p FirmwareProgress) {
			lines++
			sawFinal = sawFinal || strings.Contains(p.Log, "last unterminated line")
		}); err != nil {
			t.Fatal(err)
		}
		if lines != 100001 || !sawFinal {
			t.Fatalf("lost helper output: %d lines, final=%v", lines, sawFinal)
		}
		if _, err := os.Stat(o.RecordsPath); err != nil {
			t.Fatal("native helper did not create requested records", err)
		}
		if err := os.Remove(o.RecordsPath); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("nonzero exit", func(t *testing.T) {
		t.Setenv("SINAPIS_FIRMWARE_FIXTURE", "failure")
		err := RunFirmware(context.Background(), o, nil)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 7 {
			t.Fatal("helper failure was not preserved", err)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		t.Setenv("SINAPIS_FIRMWARE_FIXTURE", "cancel")
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if err := RunFirmware(ctx, o, nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	})
	t.Run("oversized diagnostic", func(t *testing.T) {
		t.Setenv("SINAPIS_FIRMWARE_FIXTURE", "long")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := RunFirmware(ctx, o, nil)
		if err == nil || !strings.Contains(err.Error(), "64 KiB") || ctx.Err() != nil {
			t.Fatal("oversized output did not terminate helper promptly", err)
		}
	})
}
