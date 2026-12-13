package nativeios

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/iosbuild"
)

// rcodesign 0.29.0, ad-hoc output. Independent verification covered the
// CodeDirectory pages, Info.plist and both resource hash tables.
func signedGraphicsFiles() []guestMember {
	return []guestMember{
		{"Info.plist", 1001, 0644, "285a9fd4c67852450bf13631f1319b3b25c920d6a90f4b867b9b6edbcd8a73aa"},
		{graphicsDriver, 495872, 0755, "691b6285f74c8acbbcc81299dbda48dbd982805211797bd16e0bf2d1b6f064d4"},
		{"_CodeSignature/CodeResources", 2086, 0644, "b744e195614599deeda5c575700d9c49ce907e43fd408bd8c13dd1ba2bbe19f4"},
		{graphicsPlugin, 106320, 0755, "c819c07f8136ab7c0cb1812f442a39383cd0ba75236b44e59c229e191345c1ee"},
	}
}

func signGraphics(ctx context.Context, dir, signer, bundle string) (string, error) {
	info, err := os.Stat(signer)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("graphics signing requires a local rcodesign executable")
	}
	// The first pass signs the nested plugin. A second pass derives both
	// CodeResources tables from its final bytes, not the original plugin.
	src := bundle
	for _, step := range []string{"intermediate", "signed"} {
		parent := filepath.Join(dir, step)
		if err := os.Mkdir(parent, 0700); err != nil {
			return "", err
		}
		if step == "intermediate" {
			defer os.RemoveAll(parent)
		}
		out := filepath.Join(parent, filepath.Base(bundle))
		cmd := exec.CommandContext(ctx, signer, "-C", "/dev/null", "sign", src, out)
		hideProcessWindow(cmd)
		cmd.Dir = dir
		cmd.Env = []string{"RAYON_NUM_THREADS=2", "TEMP=" + dir, "TMP=" + dir, "TMPDIR=" + dir}
		cmd.WaitDelay = 2 * time.Second
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("rcodesign %s: %w", step, errors.Join(ctx.Err(), err))
		}
		src = out
	}
	return src, nil
}

func addGraphics(ctx context.Context, payload *InstallPayload, parent, bundle, helper string, files []guestMember) error {
	rel, err := filepath.Rel(parent, bundle)
	if err != nil || !filepath.IsLocal(rel) {
		return errors.New("graphics bundle outside payload directory")
	}
	// Only admit the four exact signed outputs. Never discover extra files
	// from the signer or inherit host permissions on Windows.
	for _, f := range files {
		payload.Files = append(payload.Files, iosbuild.GuestFile{
			Source: filepath.ToSlash(filepath.Join(rel, filepath.FromSlash(f.name))),
			Target: "/mnt1" + graphicsRoot + f.name,
			Mode:   uint32(f.mode), Bytes: f.size, SHA256: f.sum,
		})
	}
	for _, dir := range []string{strings.TrimSuffix(graphicsRoot, "/"), graphicsRoot + "_CodeSignature"} {
		payload.Directories = append(payload.Directories, GuestDirectory{Path: "/mnt1" + dir})
	}
	if err := checkPayloadLayout(*payload); err != nil {
		return err
	}
	return checkPayloadSources(ctx, parent, *payload, helper)
}
