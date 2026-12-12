package nativeios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/iosbuild"
	"howett.net/plist"
)

// The test executable also acts as a native child process on Windows and Unix.
func TestMain(m *testing.M) {
	if os.Getenv("SINAPIS_GUEST_PREPARATION_FIXTURE") != "" && len(os.Args) > 1 && (os.Args[1] == "patch-preboot" || os.Args[1] == "patch-guest-executable") {
		os.Exit(guestPreparationHelper())
	}
	os.Exit(m.Run())
}

func guestPreparationHelper() int {
	f := flag.NewFlagSet(os.Args[1], flag.ContinueOnError)
	input, output := f.String("input", "", ""), f.String("output", "", "")
	donor, version := f.String("donor", "", ""), f.String("target-os", "", "")
	component := f.String("component", "", "")
	if err := f.Parse(os.Args[2:]); err != nil || *version != "26.6.2" || f.NArg() != 0 {
		return 2
	}
	if os.Args[1] == "patch-preboot" {
		*component = "preboot"
		if data, err := os.ReadFile(*donor); err != nil || string(data) != "synthetic donor" {
			return 3
		}
	} else if *donor != "" || (*component != "seputil" && *component != "launchd-cache-loader" && *component != "mobileactivationd") {
		return 4
	}
	mode := os.Getenv("SINAPIS_GUEST_PREPARATION_FIXTURE")
	if mode == "cancel" {
		fmt.Println("waiting for cancellation")
		time.Sleep(30 * time.Second)
		return 5
	}
	if mode == "fail-"+*component {
		fmt.Fprintln(os.Stderr, "synthetic helper failure")
		return 7
	}
	if mode == "missing-output" {
		return 0
	}
	data, err := os.ReadFile(*input)
	if err != nil {
		return 8
	}
	if mode == "changed-snapshot" {
		if err := os.WriteFile(*input, []byte("changed helper input"), 0600); err != nil {
			return 9
		}
	}
	data = append([]byte("prepared "+*component+":"), data...)
	if err := os.WriteFile(*output, data, 0600); err != nil {
		return 10
	}
	if *component == "mobileactivationd" {
		switch mode {
		case "changed-base":
			f, err := os.OpenFile(os.Getenv("SINAPIS_GUEST_PREPARATION_BASE"), os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				return 11
			}
			_, err = f.WriteString("\n")
			if closeErr := f.Close(); err != nil || closeErr != nil {
				return 12
			}
		case "output-race":
			if err := os.WriteFile(os.Getenv("SINAPIS_GUEST_PREPARATION_OUTPUT"), []byte("other invocation"), 0600); err != nil {
				return 13
			}
		}
	}
	fmt.Println("prepared " + *component)
	return 0
}

func guestPreparationFixture(t *testing.T) (GuestPreparationOptions, string, Inputs) {
	t.Helper()
	t.Setenv("SINAPIS_GUEST_PREPARATION_FIXTURE", "success")
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	work, inputs, payload := installFixture(t)
	root := filepath.Dir(inputs.GuestInstall.PayloadManifest)
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	o := GuestPreparationOptions{
		BaseManifest: inputs.GuestInstall.PayloadManifest,
		Originals:    filepath.Join(t.TempDir(), "guest originals 芥子"), Helper: helper,
		Donor: filepath.Join(root, "phone donor.im4p"), Output: filepath.Join(root, "final payload.json"),
	}
	for _, target := range []string{payload.Files[4].Target, payload.Files[6].Target, payload.Files[7].Target, payload.Files[8].Target} {
		write(t, filepath.Join(o.Originals, filepath.FromSlash(strings.TrimPrefix(target, "/"))), []byte("synthetic original "+target))
	}
	data, err := plist.Marshal(map[string]any{"ProductVersion": "26.6.2", "ProductBuildVersion": "23G90"}, plist.BinaryFormat)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(o.Originals, "mnt1/System/Library/CoreServices/SystemVersion.plist"), data)
	write(t, o.Donor, []byte("synthetic donor"))
	bulk := append(payload.Files[:4:4], payload.Files[5])
	payload.Files = append(bulk, payload.Files[9:]...)
	if err := writeJSON(o.BaseManifest, payload); err != nil {
		t.Fatal(err)
	}
	return o, work, inputs
}

func TestPrepareGuestPublishesPinnedFilesAcceptedByInstaller(t *testing.T) {
	o, work, inputs := guestPreparationFixture(t)
	base, err := os.ReadFile(o.BaseManifest)
	if err != nil {
		t.Fatal(err)
	}
	var log []string
	result, err := PrepareGuest(context.Background(), o, func(p iosbuild.FirmwareProgress) { log = append(log, p.Log) })
	if err != nil {
		t.Fatal(err)
	}
	if result.Manifest != o.Output || result.PrebootTarget != "/mnt6/restored-volume/usr/standalone/firmware/devicetree.img4" || result.Files != 14 || result.Bytes == 0 || len(log) != 4 {
		t.Fatalf("unexpected result: %+v, logs=%v", result, log)
	}
	inputs.GuestInstall.PayloadManifest = result.Manifest
	payload, _, _, _, err := loadInstall(context.Background(), work, inputs)
	if err != nil {
		t.Fatalf("prepared payload rejected by installer: %v", err)
	}
	var record guestPreparationRecord
	if err := readJSON(result.Record, &record); err != nil {
		t.Fatal(err)
	}
	if len(record.Files) != 4 || record.HelperSHA256 == "" || record.DonorSHA256 == "" || record.SystemVersionSHA256 == "" {
		t.Fatalf("missing preparation provenance: %+v", record)
	}
	for _, file := range record.Files {
		original, err := os.ReadFile(filepath.Join(o.Originals, filepath.FromSlash(file.Target[1:])))
		if err != nil {
			t.Fatal(err)
		}
		if string(original) != "synthetic original "+file.Target {
			t.Fatal("original was modified", file.Target)
		}
		hash := sha256.Sum256(original)
		if file.PreviousSHA256 != hex.EncodeToString(hash[:]) || file.SHA256 == file.PreviousSHA256 {
			t.Fatal("replacement hash is not bound to its original", file)
		}
	}
	for _, file := range payload.Files[:10] {
		if strings.HasPrefix(file.Source, "guest-prepared-") {
			t.Fatal("base payload file was copied into preparation", file)
		}
	}
	if after, err := os.ReadFile(o.BaseManifest); err != nil || !bytes.Equal(base, after) {
		t.Fatal("base manifest changed", err)
	}
	manifest, err := os.ReadFile(o.Output)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareGuest(context.Background(), o, nil); err == nil {
		t.Fatal("existing completed payload was overwritten")
	}
	if after, err := os.ReadFile(o.Output); err != nil || !bytes.Equal(manifest, after) {
		t.Fatal("completed payload changed", err)
	}
}

func TestPrepareGuestStreamedAppOS(t *testing.T) {
	helper, image := os.Getenv("SINAPIS_TEST_APFS_HELPER"), os.Getenv("SINAPIS_TEST_APPOS")
	if helper == "" || image == "" {
		t.Skip("requires SINAPIS_TEST_APFS_HELPER and SINAPIS_TEST_APPOS")
	}
	o, work, inputs := guestPreparationFixture(t)
	dir := filepath.Dir(o.BaseManifest)
	data, err := os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "original.dmg")
	write(t, src, data)
	merged, err := ExtractCryptex(t.Context(), CryptexExtractionOptions{
		Kind: "app", Image: src, Helper: helper, Stream: true,
		BaseManifest: o.BaseManifest, Output: filepath.Join(dir, "merged.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	o.APFSHelper, o.BaseManifest = helper, merged.Manifest
	result, err := PrepareGuest(t.Context(), o, nil)
	if err != nil {
		t.Fatal(err)
	}
	inputs.GuestInstall.PayloadManifest = result.Manifest
	inputs.APFSHelper = helper
	payload, _, _, _, err := loadInstall(t.Context(), work, inputs)
	if err != nil || len(payload.Files) != 1111 || payload.Files[10].APFSPath == "" {
		t.Fatal("streamed payload lost during preparation", len(payload.Files), err)
	}
	inputs.APFSHelper = ""
	if _, _, _, _, err := loadInstall(t.Context(), work, inputs); err == nil {
		t.Fatal("accepted streamed manifest without trusted helper")
	}
}

func TestPrepareGuestChecksRequiredComponentsBeforeReadingFiles(t *testing.T) {
	o, _, _ := guestPreparationFixture(t)
	var base InstallPayload
	if err := readJSON(o.BaseManifest, &base); err != nil {
		t.Fatal(err)
	}
	base.Files = base.Files[1:]
	base.Files[0].Source = "does-not-exist"
	if err := writeJSON(o.BaseManifest, base); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareGuest(t.Context(), o, nil); err == nil || !strings.Contains(err.Error(), "prepared CFW payload is missing") {
		t.Fatal("expected missing component before source I/O", err)
	}
	assertNoPreparedGuest(t, o)
}

func TestPrepareGuestRejectsInvalidInputsBeforeStartingHelper(t *testing.T) {
	for _, scenario := range []string{"wrong build", "missing original", "ambiguous preboot", "outside output", "incomplete base", "existing target", "invalid base hash"} {
		t.Run(scenario, func(t *testing.T) {
			o, _, _ := guestPreparationFixture(t)
			var base InstallPayload
			if err := readJSON(o.BaseManifest, &base); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "wrong build":
				data, err := plist.Marshal(map[string]any{"ProductVersion": "26.6.2", "ProductBuildVersion": "wrong"}, plist.XMLFormat)
				if err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(o.Originals, "mnt1/System/Library/CoreServices/SystemVersion.plist"), data)
			case "missing original":
				if err := os.Remove(filepath.Join(o.Originals, "mnt1/usr/libexec/seputil")); err != nil {
					t.Fatal(err)
				}
			case "ambiguous preboot":
				write(t, filepath.Join(o.Originals, "mnt6/other-volume/usr/standalone/firmware/devicetree.img4"), []byte("other volume"))
			case "outside output":
				o.Output = filepath.Join(t.TempDir(), "payload.json")
			case "incomplete base":
				base.Files = base.Files[1:]
			case "existing target":
				base.Files[0].Target = "/mnt1/usr/libexec/seputil"
			case "invalid base hash":
				base.Files[0].SHA256 = strings.Repeat("0", 64)
			}
			if err := writeJSON(o.BaseManifest, base); err != nil {
				t.Fatal(err)
			}
			calls := 0
			if _, err := PrepareGuest(context.Background(), o, func(iosbuild.FirmwareProgress) { calls++ }); err == nil {
				t.Fatal("invalid guest preparation accepted")
			}
			if calls != 0 {
				t.Fatal("helper ran with invalid inputs", calls)
			}
			assertNoPreparedGuest(t, o)
		})
	}
}

func TestPrepareGuestFailureAndCancellationKeepManifestUnpublished(t *testing.T) {
	for _, mode := range []string{"fail-seputil", "missing-output", "cancel", "changed-base", "changed-snapshot", "output-race"} {
		t.Run(mode, func(t *testing.T) {
			o, _, _ := guestPreparationFixture(t)
			t.Setenv("SINAPIS_GUEST_PREPARATION_FIXTURE", mode)
			t.Setenv("SINAPIS_GUEST_PREPARATION_BASE", o.BaseManifest)
			t.Setenv("SINAPIS_GUEST_PREPARATION_OUTPUT", o.Output)
			ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			var emit func(iosbuild.FirmwareProgress)
			started := false
			if mode == "cancel" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				defer cancel()
				emit = func(p iosbuild.FirmwareProgress) {
					if p.Log == "waiting for cancellation" {
						started = true
						cancel()
					}
				}
			}
			_, err := PrepareGuest(ctx, o, emit)
			if err == nil {
				t.Fatal("failed preparation published success")
			}
			if mode == "cancel" && (!started || !errors.Is(err, context.Canceled)) {
				t.Fatal("live helper cancellation failed", started, err)
			}
			if mode == "output-race" {
				if data, err := os.ReadFile(o.Output); err != nil || string(data) != "other invocation" {
					t.Fatal("other output was modified", err)
				}
				if err := os.Remove(o.Output); err != nil {
					t.Fatal(err)
				}
			}
			assertNoPreparedGuest(t, o)
		})
	}
}

func assertNoPreparedGuest(t *testing.T, o GuestPreparationOptions) {
	t.Helper()
	if _, err := os.Lstat(o.Output); !os.IsNotExist(err) {
		t.Fatal("failed preparation published a manifest", err)
	}
	stages, err := filepath.Glob(filepath.Join(filepath.Dir(o.BaseManifest), "guest-prepared-*"))
	if err != nil || len(stages) != 0 {
		t.Fatal("failed preparation left outputs", stages, err)
	}
}

func TestGuestOriginalCannotEscapeSnapshotRoot(t *testing.T) {
	o, _, _ := guestPreparationFixture(t)
	outside := filepath.Join(t.TempDir(), "outside")
	write(t, outside, []byte("outside original"))
	name := filepath.Join(o.Originals, "mnt1/usr/libexec/seputil")
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, name); err != nil {
		t.Skip("host does not support creating symlinks", err)
	}
	if _, err := PrepareGuest(context.Background(), o, nil); err == nil {
		t.Fatal("external original accepted")
	}
	assertNoPreparedGuest(t, o)
}
