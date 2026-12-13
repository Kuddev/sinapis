package iosbuild

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestGuestPatchUsesNativeArgumentsAndNewOutputs(t *testing.T) {
	f := firmwareOptions(t)
	o := GuestPatchOptions{Helper: f.Helper, Version: "26.6.2", Component: "preboot",
		Input:  filepath.Join(filepath.Dir(f.Helper), "restored tree 芥子.img4"),
		Donor:  filepath.Join(filepath.Dir(f.Helper), "phone donor.im4p"),
		Output: filepath.Join(filepath.Dir(f.Helper), "patched output.img4"),
	}
	for _, name := range []string{o.Input, o.Donor} {
		if err := os.WriteFile(name, []byte("synthetic component"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd, err := GuestPatchCommand(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{o.Helper, "patch-preboot", "--donor", o.Donor, "--target-os", "26.6.2", "--input", o.Input, "--output", o.Output}
	if !reflect.DeepEqual(cmd.Args, want) || cmd.Dir != filepath.Dir(o.Output) {
		t.Fatalf("wrong native command: %#v", cmd)
	}
	for _, component := range []string{"seputil", "launchd-cache-loader", "mobileactivationd"} {
		copy := o
		copy.Component, copy.Donor = component, ""
		cmd, err := GuestPatchCommand(context.Background(), copy)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{o.Helper, "patch-guest-executable", "--component", component, "--target-os", "26.6.2", "--input", o.Input, "--output", o.Output}
		if !reflect.DeepEqual(cmd.Args, want) {
			t.Fatal("wrong component command", cmd.Args)
		}
	}
	for _, change := range []func(*GuestPatchOptions){
		func(o *GuestPatchOptions) { o.Version = "27.0" },
		func(o *GuestPatchOptions) { o.Component = "watchdogd" },
		func(o *GuestPatchOptions) { o.Component = "seputil" },
		func(o *GuestPatchOptions) { o.Donor = "" },
		func(o *GuestPatchOptions) { o.Input = "relative.img4" },
		func(o *GuestPatchOptions) { o.Output = o.Input },
		func(o *GuestPatchOptions) { o.Output = o.Donor },
		func(o *GuestPatchOptions) { o.Output = filepath.Join(o.Output, "missing-parent") },
	} {
		copy := o
		change(&copy)
		if _, err := GuestPatchCommand(context.Background(), copy); err == nil {
			t.Fatalf("invalid patch accepted: %+v", copy)
		}
	}
}
