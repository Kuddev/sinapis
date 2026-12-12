package nativemacos

import (
	"bytes"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func bootFixture(t *testing.T, binary bool, bad string) []byte {
	t.Helper()
	digest := sha512.Sum384([]byte("firmware"))
	if bad == "digest" {
		digest[0] ^= 1
	}
	add := func(k, path string) string {
		return fmt.Sprintf("<key>%s</key><dict><key>Info</key><dict><key>Path</key><string>%s</string></dict><key>Digest</key><data>%s</data></dict>", k, path, base64.StdEncoding.EncodeToString(digest[:]))
	}
	fields := add("KernelCache", "kernelcache.release.vma2") + add("DeviceTree", "Firmware/tree") + add("RestoreDeviceTree", "Firmware/tree") + add("BaseSystem", "base.dmg") + add("SystemVolume", "root_hash") + add("Ap,AVB", "avb") + add("AuxKC", "aux")
	switch bad {
	case "collision":
		fields += add("AVB", "avb")
	case "ambiguous":
		fields += add("StaticTrustCache", "aux")
	case "missing":
		fields += add("RestoreTrustCache", "absent")
	}
	ids := strings.Replace(restoreIdentity("Erase", "system.dmg.aea", "ram.dmg"), "<key>Manifest</key><dict>", "<key>Manifest</key><dict>"+fields, 1)
	return restoreZIP(t, ids, binary, bytes.Repeat([]byte("root"), 100000))
}

func TestVirtualMacBootPlan(t *testing.T) {
	for _, binary := range []bool{true, false} {
		archive := bootFixture(t, binary, "")
		name := filepath.Join(t.TempDir(), "mac.ipsw")
		if err := os.WriteFile(name, archive, 0600); err != nil {
			t.Fatal(err)
		}
		local, err := OpenLocalIPSW(t.Context(), name, macProduct, "Erase")
		if err != nil {
			t.Fatal(err)
		}
		defer local.Close()
		srv := serveRestore(t, archive, nil)
		remote, err := OpenRemoteIPSW(t.Context(), srv.Client(), srv.URL, macProduct, "Erase")
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range []*IPSW{local, remote} {
			plan, err := r.BootPlan()
			if err != nil || len(plan.Payloads) != 7 || plan.RootFS.Bytes != 400000 {
				t.Fatal(plan, err)
			}
			for _, p := range plan.Payloads {
				if p.Component == SystemImage || p.Component == RestoreDeviceTree {
					t.Fatal(p)
				}
			}
			if _, err := r.BootPlan(CanonicalMetadata); err == nil {
				t.Fatal("missing metadata")
			}
			for _, kind := range []Component{KernelCache, DeviceTree, RestoreDeviceTree, BaseSystem, AuxKC, AVB, SystemVolume} {
				var buf bytes.Buffer
				if _, err := r.Stream(t.Context(), kind, &buf, ""); err != nil || buf.String() != "firmware" {
					t.Fatal(kind, buf.String(), err)
				}
			}
		}
	}
}

func TestVirtualMacRejectConflicts(t *testing.T) {
	for _, binary := range []bool{true, false} {
		for _, bad := range []string{"digest", "missing", "collision", "ambiguous"} {
			s := serveRestore(t, bootFixture(t, binary, bad), nil)
			r, err := OpenRemoteIPSW(t.Context(), s.Client(), s.URL, macProduct, "Erase")
			if bad == "digest" {
				if err != nil {
					t.Fatal(err)
				}
				_, err = r.Stream(t.Context(), AVB, io.Discard, "")
			}
			if err == nil {
				t.Fatal(bad)
			}
		}
	}
}

// Read the index and two small signed entries. The kernel is opt-in.
func TestVirtualMacBootIndexCDN(t *testing.T) {
	url := os.Getenv("SINAPIS_TEST_MAC_INDEX_URL")
	if url == "" {
		t.Skip("optional UniversalMac metadata check")
	}
	r, err := OpenRemoteIPSW(t.Context(), nil, url, macProduct, "Erase")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := r.BootPlan()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s root=%d selected=%d", r.Info.Build, plan.RootFS.Bytes, len(plan.Payloads))
	kinds := []Component{DeviceTree, SystemVolume}
	if os.Getenv("SINAPIS_TEST_MAC_INDEX_KERNEL") == "1" {
		kinds = append(kinds, KernelCache)
	}
	for _, kind := range kinds {
		limit := int64(1 << 20)
		if kind == KernelCache {
			limit = 64 << 20
		}
		img, ok := r.Image(kind)
		if !ok || img.Bytes > limit || img.CompressedBytes > limit || len(img.ManifestDigest) != 96 {
			t.Fatal(kind, img)
		}
		hash, err := r.Stream(t.Context(), kind, io.Discard, "")
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s %d bytes %s", kind, img.Bytes, hash)
	}
}

func TestVirtualMacRestoreDigest(t *testing.T) {
	for _, pair := range [][2]string{{"dtre", "rdtr"}, {"krnl", "rkrn"}} {
		payload := []byte("0\x12\x16\x04IM4P\x16\x04" + pair[0] + "123456")
		sum := sha512.Sum384(payload)
		restore := sha512.Sum384(bytes.Replace(payload, []byte(pair[0]), []byte(pair[1]), 1))
		img := Image{Bytes: int64(len(payload)), CRC32: crc32.ChecksumIEEE(payload), ManifestDigest: fmt.Sprintf("%x", sum), RestoreType: pair[1], RestoreDigest: fmt.Sprintf("%x", restore)}
		var out bytes.Buffer
		if _, err := (&IPSW{}).verifyStream(t.Context(), img, bytes.NewReader(payload), &out, ""); err != nil || !bytes.Equal(payload, out.Bytes()) {
			t.Fatal(err)
		}
		img.RestoreDigest = img.ManifestDigest
		if _, err := (&IPSW{}).verifyStream(t.Context(), img, bytes.NewReader(payload), io.Discard, ""); err == nil {
			t.Fatal("wrong restore hash")
		}
	}
}
