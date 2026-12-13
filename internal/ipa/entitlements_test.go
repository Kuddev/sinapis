package ipa

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func rightsBlob(doc []byte, n int) []byte {
	b := make([]byte, 20+8*n+len(doc))
	for i, k := range []uint32{0xfade0cc0, uint32(len(b)), uint32(n)} {
		binary.BigEndian.PutUint32(b[4*i:], k)
	}
	for i := range n {
		binary.BigEndian.PutUint32(b[12+8*i:], 5)
		binary.BigEndian.PutUint32(b[16+8*i:], uint32(12+8*n))
	}
	binary.BigEndian.PutUint32(b[12+8*n:], 0xfade7171)
	binary.BigEndian.PutUint32(b[16+8*n:], uint32(8+len(doc)))
	copy(b[20+8*n:], doc)
	return b
}

func TestEntitlementMalformed(t *testing.T) {
	doc := []byte("<plist><dict><key>a</key><true/></dict></plist>")
	der := rightsBlob([]byte{0x31, 0}, 1)
	der[15], der[23] = 7, 0x72
	bad := rightsBlob(doc, 1)
	bad[16] = 1
	dup := []byte("<plist><dict><key>a</key><true/><key>a</key><false/></dict></plist>")
	for _, blob := range [][]byte{bad, rightsBlob(doc, 2), der, rightsBlob(dup, 1), rightsBlob([]byte(strings.Repeat("<array>", 50)), 1)} {
		if _, _, err := rights(blob); err == nil {
			t.Fatal("accepted malformed or DER-only entitlement slot")
		}
	}
}

func TestEntitlementPerSlice(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	tree := signedTree{root: root}
	values := map[string]any{"com.apple.security.application-groups": []string{"group.hidden"}, "feature": map[string]any{"key": true}, "get-task-allow": true, "com.apple.private.debug": "private-value"}
	a := rightsBlob(testfixture.Plist(t, values, plist.XMLFormat), 1)
	b := rightsBlob(testfixture.Plist(t, map[string]any{"other": false}, plist.XMLFormat), 1)
	if err := root.WriteFile("app", append(a, b...), 0600); err != nil {
		t.Fatal(err)
	}
	args, err := tree.entitlementArgs(Binary{Path: "app", Slices: []Slice{
		{Arch: "arm64", CodeSigned: true, fatIndex: 1, sigLength: uint64(len(a))},
		{Arch: "arm64e", CodeSigned: true, start: uint64(len(a)), sigLength: uint64(len(b))},
	}})
	if err != nil || len(args) != 4 || !strings.HasPrefix(args[1], "@1:") || !strings.HasPrefix(args[3], "@0:") {
		t.Fatal(args, err)
	}
	audit, _ := json.Marshal(tree.changes)
	if len(tree.changes) != 1 || !slices.Equal(tree.changes[0].Removed, []string{"com.apple.private.debug", "get-task-allow"}) || bytes.Contains(audit, []byte("hidden")) || bytes.Contains(audit, []byte("private-value")) {
		t.Fatal(string(audit))
	}
	delete(values, "com.apple.private.debug")
	delete(values, "get-task-allow")
	for i, blob := range [][]byte{rightsBlob(testfixture.Plist(t, values, plist.XMLFormat), 1), b} {
		slots, err := tree.verifyRights("app", i, blob, nil)
		if err != nil || len(slots[5]) != 32 {
			t.Fatal(slots, err)
		}
	}
	if _, err := tree.verifyRights("app", 0, b, nil); err == nil {
		t.Fatal("allowed cross-slice entitlement substitution")
	}
}

func TestRCodesignEntitlements(t *testing.T) {
	t.Run("thin", func(t *testing.T) { testResign(t, false) })
	t.Run("fat", func(t *testing.T) { testResign(t, true) })
}

func testResign(t *testing.T, fat bool) {
	signer, src := os.Getenv("SINAPIS_TEST_RCODESIGN"), os.Getenv("SINAPIS_TEST_SIGN_IPA")
	if signer == "" || src == "" {
		t.Skip("requires rcodesign and a development IPA")
	}
	dir := t.TempDir()
	stage := filepath.Join(dir, "stage")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	a, err := openArchive(t.Context(), f, stat.Size())
	if err != nil {
		t.Fatal(err)
	}
	tree := signedTree{root: root}
	for _, z := range a.zip.File {
		if strings.HasPrefix(z.Name, a.root) {
			if err := tree.stage(t.Context(), z, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	doc := testfixture.Plist(t, map[string]any{"get-task-allow": true, "com.apple.security.application-groups": []string{"group.example"}}, plist.XMLFormat)
	name := filepath.Join(dir, "input.plist")
	if err := os.WriteFile(name, doc, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-C", "/dev/null", "sign", "--shallow", "--timestamp-url", "none", "--entitlements-xml-file"}
	if fat {
		// Build a signing fixture only. Changing the second header's subtype
		// exercises the arm64e FAT entry, not arm64e instruction execution.
		meta, err := readMetadata(t.Context(), a.files[a.root+"Info.plist"])
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(stage, a.root, meta.Executable)
		st, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		if st.Size() > 4<<20 {
			t.Skip("requires a small arm64 fixture")
		}
		thin, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if len(thin) < 32 || binary.LittleEndian.Uint32(thin) != 0xfeedfacf || binary.LittleEndian.Uint32(thin[4:]) != cpuTypeARM64 {
			t.Skip("requires a thin arm64 fixture")
		}
		const page = 16384
		both := make([]byte, page)
		binary.BigEndian.PutUint32(both, 0xcafebabe)
		binary.BigEndian.PutUint32(both[4:], 2)
		for i, subtype := range []uint32{0, 2} {
			both = append(both, make([]byte, (-len(both))&(page-1))...)
			for j, v := range []uint32{cpuTypeARM64, subtype, uint32(len(both)), uint32(len(thin)), 14} {
				binary.BigEndian.PutUint32(both[8+20*i+4*j:], v)
			}
			binary.LittleEndian.PutUint32(thin[8:], subtype)
			both = append(both, thin...)
		}
		if err := os.WriteFile(file, both, 0700); err != nil {
			t.Fatal(err)
		}
		other := testfixture.Plist(t, map[string]any{"com.apple.security.application-groups": []string{"group.different"}}, plist.XMLFormat)
		if err := os.WriteFile(filepath.Join(dir, "other.plist"), other, 0600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "@0:input.plist", "--entitlements-xml-file", "@1:other.plist")
	} else {
		args = append(args, "input.plist")
	}
	cmd := exec.CommandContext(t.Context(), signer, append(args, filepath.Join(stage, a.root))...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	tmp, err := os.Create(filepath.Join(dir, "app.ipa"))
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(tmp)
	if err := errors.Join(zw.AddFS(os.DirFS(stage)), zw.Close(), tmp.Close()); err != nil {
		t.Fatal(err)
	}
	result, err := Prepare(t.Context(), tmp.Name(), filepath.Join(dir, "signed.ipa"), Options{Signer: signer})
	if err != nil || !result.AdHocSigned || len(result.Entitlements) != 1 || !slices.Equal(result.Entitlements[0].Removed, []string{"get-task-allow"}) {
		t.Fatal(result, err)
	}
	if fat {
		info, err := Inspect(result.Output)
		if err != nil || len(info.Binaries[0].Slices) != 2 || info.Binaries[0].Slices[1].Arch != "arm64e" || result.Entitlements[0].Arch != "arm64" {
			t.Fatal(info, err, result)
		}
	}
}
