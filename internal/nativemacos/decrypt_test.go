package nativemacos

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pinBytes(b []byte) ImagePin { return ImagePin{int64(len(b)), fmt.Sprintf("%x", sha256.Sum256(b))} }

// Synthetic filter exercises process and pipe handling without product keys.
func TestAEAFilter(t *testing.T) {
	if os.Getenv("SINAPIS_TEST_AEA_CHILD") != "1" {
		return
	}
	if os.Getenv("SINAPIS_TEST_AEA_FAIL") == "1" {
		fmt.Fprint(os.Stderr, "private helper details")
		os.Exit(31)
	}
	if _, err := ReadAEAHeader(os.Stdin, 1<<30); err != nil {
		os.Exit(32)
	}
	if _, err := io.CopyN(io.Discard, os.Stdin, 144); err != nil {
		os.Exit(33)
	}
	if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
		os.Exit(34)
	}
	os.Exit(0)
}

func TestAEAStreamPins(t *testing.T) {
	raw := bytes.Repeat([]byte("decoded"), 50000)
	data := append(testAEA("metadata\x00test"), raw...)
	archive := restoreZIP(t, restoreIdentity("Erase", "system.dmg.aea", "ram.dmg"), true, data)
	srv := serveRestore(t, archive, nil)
	r, err := OpenRemoteIPSW(t.Context(), srv.Client(), srv.URL, macProduct, "Erase")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("SINAPIS_TEST_AEA_CHILD", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := CommandDecryptor{Path: exe, Args: []string{"-test.run=^TestAEAFilter$"}}
	for _, tc := range []string{"ok", "input size", "input hash", "short", "long", "output hash", "missing pin", "cancel", "reject"} {
		t.Run(tc, func(t *testing.T) {
			cipher, plain := pinBytes(data), pinBytes(raw)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch tc {
			case "input size":
				cipher.Bytes++
			case "input hash":
				cipher.SHA256 = plain.SHA256
			case "short":
				plain.Bytes++
			case "long":
				plain.Bytes--
			case "output hash":
				plain.SHA256 = cipher.SHA256
			case "missing pin":
				plain.SHA256 = ""
			case "cancel":
				cancel()
			case "reject":
				t.Setenv("SINAPIS_TEST_AEA_FAIL", "1")
			}
			var out bytes.Buffer
			err := r.DecryptAEA(ctx, SystemImage, cipher, plain, helper, &out)
			if (err == nil) != (tc == "ok") || err == nil && !bytes.Equal(out.Bytes(), raw) || int64(out.Len()) > plain.Bytes {
				t.Fatal(err, out.Len())
			}
			if err != nil && strings.Contains(err.Error(), "private helper") {
				t.Fatal("exposed diagnostics")
			}
			if tc == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
	if files, err := filepath.Glob(filepath.Join(tmp, "*")); err != nil || len(files) > 0 {
		t.Fatal(files, err)
	}
}
