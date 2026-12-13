package iosbuild

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"howett.net/plist"
)

func manifestFixtures(t *testing.T) ([]byte, []byte, []byte, []byte) {
	t.Helper()
	makeIdentity := func(board, variant string) plistMap {
		components := plistMap{}
		for _, name := range []string{"LLB", "iBSS", "iBEC", "iBoot", "Ap,RestoreSecurePageTableMonitor", "Ap,RestoreTrustedExecutionMonitor", "Ap,SecurePageTableMonitor", "Ap,TrustedExecutionMonitor", "DeviceTree", "RestoreDeviceTree", "SEP", "RestoreSEP", "KernelCache", "RestoreKernelCache", "RestoreRamDisk", "RestoreTrustCache", "RecoveryMode", "Ap,SystemVolumeCanonicalMetadata", "OS", "StaticTrustCache", "SystemVolume"} {
			components[name] = plistMap{"Info": plistMap{"Path": "Firmware/all_flash/" + board + "-" + variant + "-" + name + ".im4p"}, "Digest": []byte(variant)}
		}
		return plistMap{"Info": plistMap{"DeviceClass": board, "Variant": variant, "NeRDEpoch": uint64(1)}, "Manifest": components, "NeRDEpoch": uint64(2), "Ap,OSEnvironment": "trusted", "RestoreAttestationMode": "test"}
	}
	encode := func(v any) []byte {
		data, err := plist.Marshal(v, plist.BinaryFormat)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	phone := encode(plistMap{"SupportedProductTypes": []string{"iPhone17,3"}, "BuildIdentities": []any{makeIdentity("d47ap", "erase")}, "ProductVersion": "26.6.2", "ProductBuildVersion": "23G90"})
	cloud := encode(plistMap{"BuildIdentities": []any{makeIdentity("vresearch101ap", "production"), makeIdentity("vresearch101ap", "research"), makeIdentity("vphone600ap", "production"), makeIdentity("vphone600ap", "research")}, "ManifestVersion": uint64(1), "ProductVersion": "26.4", "ProductBuildVersion": "23E5207q"})
	restore := func(board, product string) []byte {
		return encode(plistMap{"ProductVersion": "26.4", "ProductBuildVersion": "23E5207q", "DeviceMap": []any{plistMap{"BoardConfig": board}}, "SupportedProductTypeIDs": plistMap{"DFU": []any{uint64(0x1227)}, "Recovery": []any{uint64(0x1280)}}, "SupportedProductTypes": []string{product}, "SystemRestoreImageFileSystems": plistMap{"User": "APFS"}})
	}
	return phone, cloud, restore("d47ap", "iPhone17,3"), restore("vphone600ap", "iPhone99,11")
}

func TestHybridManifestKeepsCorrectComponentOrigins(t *testing.T) {
	a, b, c, d := manifestFixtures(t)
	result, err := GenerateHybridManifests(a, b, c, d)
	if err != nil {
		t.Fatal(err)
	}
	build, err := decodePlist(result.BuildManifest)
	if err != nil {
		t.Fatal(err)
	}
	identities, err := mapList(build["BuildIdentities"])
	if err != nil || len(identities) != 1 {
		t.Fatalf("identities=%v %v", identities, err)
	}
	identity := identities[0]
	if identity["ApChipID"] != "0xFE01" || identity["Ap,Target"] != "VRESEARCH101AP" {
		t.Fatalf("DFU target=%v", identity)
	}
	for _, name := range []string{"NeRDEpoch", "RestoreAttestationMode", "Ap,OSEnvironment"} {
		if _, ok := identity[name]; ok {
			t.Errorf("removed key retained: %s", name)
		}
	}
	manifest := identity["Manifest"].(map[string]any)
	origins := map[string]string{"LLB": "vresearch101ap-production", "iBoot": "vresearch101ap-research", "SEP": "vphone600ap-production", "KernelCache": "vphone600ap-research", "OS": "d47ap-erase"}
	for name, origin := range origins {
		entry := manifest[name].(map[string]any)
		info := entry["Info"].(map[string]any)
		if !strings.Contains(info["Path"].(string), origin) {
			t.Errorf("%s came from %s", name, info["Path"])
		}
	}
	tree := manifest["DeviceTree"].(map[string]any)["Info"].(map[string]any)["Path"]
	if tree != "Firmware/all_flash/DeviceTree.vphone600ap.guest.im4p" {
		t.Fatal("guest device tree not separated")
	}
	if !plistStringsContain(build["SupportedProductTypes"], "iPhone99,11") {
		t.Fatal("virtual restore product missing")
	}
	original, _ := decodePlist(a)
	if original["ProductVersion"] != "26.6.2" {
		t.Fatal("input manifest mutated")
	}
}

func TestHybridManifestRejectsMissingBoardOrUnsafeComponents(t *testing.T) {
	a, b, c, d := manifestFixtures(t)
	cloud, _ := decodePlist(b)
	identities, _ := mapList(cloud["BuildIdentities"])
	identities[2]["Info"].(map[string]any)["DeviceClass"] = "other"
	changed, _ := plist.Marshal(cloud, plist.BinaryFormat)
	if _, err := GenerateHybridManifests(a, changed, c, d); err == nil {
		t.Fatal("research-board fallback silently accepted")
	}
	cloud, _ = decodePlist(b)
	identities, _ = mapList(cloud["BuildIdentities"])
	identities[0]["Manifest"].(map[string]any)["LLB"].(map[string]any)["Info"].(map[string]any)["Path"] = "../escape"
	changed, _ = plist.Marshal(cloud, plist.BinaryFormat)
	if _, err := GenerateHybridManifests(a, changed, c, d); err == nil {
		t.Fatal("unsafe component accepted")
	}
}

func TestMergeRestoreTreePreservesOriginalAndCanRepeat(t *testing.T) {
	a, b, c, d := manifestFixtures(t)
	phone, cloud := t.TempDir(), t.TempDir()
	for _, item := range []struct {
		dir    string
		bm, rp []byte
	}{{phone, a, c}, {cloud, b, d}} {
		os.WriteFile(filepath.Join(item.dir, "BuildManifest.plist"), item.bm, 0600)
		os.WriteFile(filepath.Join(item.dir, "Restore.plist"), item.rp, 0600)
		doc, _ := decodePlist(item.bm)
		ids, _ := mapList(doc["BuildIdentities"])
		for _, id := range ids {
			for _, entry := range id["Manifest"].(map[string]any) {
				name := entry.(map[string]any)["Info"].(map[string]any)["Path"].(string)
				target := filepath.Join(item.dir, filepath.FromSlash(name))
				os.MkdirAll(filepath.Dir(target), 0700)
				os.WriteFile(target, []byte(name), 0600)
			}
		}
	}
	for _, dir := range []string{"agx", "all_flash", "ane", "dfu", "pmp"} {
		os.MkdirAll(filepath.Join(cloud, "Firmware", dir), 0700)
	}
	result, err := MergeRestoreTree(context.Background(), phone, cloud, nil)
	if err != nil {
		t.Fatal(err)
	}
	if backup, err := os.ReadFile(filepath.Join(phone, "iPhone-BuildManifest.plist")); err != nil || string(backup) != string(a) {
		t.Fatal("original manifest not preserved")
	}
	if got, err := os.ReadFile(filepath.Join(phone, "Firmware/all_flash/DeviceTree.vphone600ap.guest.im4p")); err != nil || string(got) != result.GuestDeviceTreeSource {
		t.Fatalf("guest tree=%s %v", got, err)
	}
	if _, err := MergeRestoreTree(context.Background(), phone, cloud, nil); err != nil {
		t.Fatalf("repeat failed: %v", err)
	}
}
