package iosbuild

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"howett.net/plist"
)

// HybridManifests is the unpatched restore metadata. The upstream firmware
// patcher and restore-ticket validation must run after this preparation stage.
type HybridManifests struct {
	BuildManifest, Restore []byte
	GuestDeviceTreeSource  string
}

type plistMap = map[string]any

// GenerateHybridManifests ports the iPhone17,3 branch of vphone-cli's MIT
// FirmwareManifest.swift at 36bb0e5. Only cloudOS containing both production and
// research vphone600ap identities is supported; research-board kernel rebuilding
// is a separate capability and is never inferred from another IPSW.
func GenerateHybridManifests(iphoneBuild, cloudBuild, iphoneRestore, cloudRestore []byte) (HybridManifests, error) {
	var result HybridManifests
	phone, err := decodePlist(iphoneBuild)
	if err != nil {
		return result, err
	}
	cloud, err := decodePlist(cloudBuild)
	if err != nil {
		return result, err
	}
	phoneRP, err := decodePlist(iphoneRestore)
	if err != nil {
		return result, err
	}
	cloudRP, err := decodePlist(cloudRestore)
	if err != nil {
		return result, err
	}
	if !plistStringsContain(phone["SupportedProductTypes"], "iPhone17,3") {
		return result, errors.New("恢复源不是 iPhone17,3")
	}
	identities, err := mapList(cloud["BuildIdentities"])
	if err != nil {
		return result, err
	}
	prod, research, err := cloudPair(identities, "vresearch101ap")
	if err != nil {
		return result, err
	}
	runtimeProd, runtimeResearch, err := cloudPair(identities, "vphone600ap")
	if err != nil {
		return result, err
	}
	phoneIdentities, err := mapList(phone["BuildIdentities"])
	if err != nil {
		return result, err
	}
	var iphone plistMap
	for _, identity := range phoneIdentities {
		info, _ := identity["Info"].(map[string]any)
		variant, _ := info["Variant"].(string)
		variant = strings.ToLower(variant)
		if info["DeviceClass"] == "d47ap" && !strings.Contains(variant, "research") && !strings.Contains(variant, "upgrade") && !strings.Contains(variant, "recovery") {
			iphone = identity
			break
		}
	}
	if iphone == nil {
		return result, errors.New("iPhone 恢复源缺少 d47ap erase identity")
	}
	identity := cloneMap(prod)
	info, ok := identity["Info"].(map[string]any)
	if !ok {
		return result, errors.New("PCC identity 缺少 Info")
	}
	identity["Ap,ProductType"], identity["Ap,Target"], identity["Ap,TargetType"] = "ComputeModule14,2", "VRESEARCH101AP", "vresearch101"
	identity["ApBoardID"], identity["ApChipID"], identity["ApSecurityDomain"] = "0x90", "0xFE01", "0x01"
	delete(identity, "Ap,OSEnvironment")
	for _, key := range []string{"NeRDEpoch", "RestoreAttestationMode"} {
		delete(identity, key)
		delete(info, key)
	}
	info["FDRSupport"] = false
	info["Variant"] = "Darwin Cloud Customer Erase Install (IPSW)"
	info["VariantContents"] = plistMap{"BasebandFirmware": "Release", "DCP": "DarwinProduction", "DFU": "DarwinProduction", "Firmware": "DarwinProduction", "InitiumBaseband": "Production", "InstalledKernelCache": "Production", "InstalledSPTM": "Production", "OS": "Production", "RestoreKernelCache": "Production", "RestoreRamDisk": "Production", "RestoreSEP": "DarwinProduction", "RestoreSPTM": "Production", "SEP": "DarwinProduction", "VinylFirmware": "Release"}
	manifest := plistMap{}
	groups := []struct {
		source plistMap
		names  []string
	}{
		{prod, []string{"LLB", "iBSS", "iBEC", "Ap,RestoreSecurePageTableMonitor", "Ap,RestoreTrustedExecutionMonitor", "Ap,SecurePageTableMonitor", "RestoreRamDisk", "RestoreTrustCache"}},
		{research, []string{"iBoot", "Ap,TrustedExecutionMonitor"}},
		{runtimeProd, []string{"DeviceTree", "RestoreDeviceTree", "SEP", "RestoreSEP", "RestoreKernelCache"}},
		{runtimeResearch, []string{"KernelCache"}},
		{iphone, []string{"Ap,SystemVolumeCanonicalMetadata", "OS", "StaticTrustCache", "SystemVolume"}},
	}
	for _, group := range groups {
		for _, name := range group.names {
			entry, err := manifestEntry(group.source, name)
			if err != nil {
				return result, err
			}
			manifest[name] = entry
		}
	}
	if recovery, err := manifestEntry(runtimeProd, "RecoveryMode"); err == nil {
		manifest["RecoveryMode"] = recovery
	}
	tree := manifest["DeviceTree"].(map[string]any)
	treeInfo := tree["Info"].(map[string]any)
	result.GuestDeviceTreeSource = treeInfo["Path"].(string)
	treeInfo["Path"] = "Firmware/all_flash/DeviceTree.vphone600ap.guest.im4p"
	identity["Manifest"] = manifest
	build := plistMap{"BuildIdentities": []any{identity}, "SupportedProductTypes": []string{"iPhone99,11"}}
	for _, key := range []string{"ManifestVersion", "ProductBuildVersion", "ProductVersion"} {
		value, ok := cloud[key]
		if !ok {
			return result, fmt.Errorf("PCC BuildManifest 缺少 %s", key)
		}
		build[key] = value
	}
	restore, err := hybridRestore(phoneRP, cloudRP)
	if err != nil {
		return result, err
	}
	result.BuildManifest, err = plist.Marshal(build, plist.XMLFormat)
	if err != nil {
		return result, err
	}
	result.Restore, err = plist.Marshal(restore, plist.XMLFormat)
	return result, err
}

func decodePlist(data []byte) (plistMap, error) {
	if len(data) == 0 || len(data) > maxManifestBytes {
		return nil, errors.New("恢复 plist 大小超限")
	}
	var result plistMap
	if _, err := plist.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("恢复 plist 不是字典")
	}
	return result, nil
}
func mapList(value any) ([]plistMap, error) {
	items, ok := value.([]any)
	if !ok || len(items) == 0 {
		return nil, errors.New("恢复 plist 缺少 identity 列表")
	}
	result := make([]plistMap, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, errors.New("恢复 plist identity 不是字典")
		}
		result = append(result, m)
	}
	return result, nil
}
func cloneValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return cloneMap(v)
	case []any:
		r := make([]any, len(v))
		for i := range v {
			r[i] = cloneValue(v[i])
		}
		return r
	case []byte:
		return append([]byte(nil), v...)
	default:
		return value
	}
}
func cloneMap(value plistMap) plistMap {
	out := make(plistMap, len(value))
	for key, value := range value {
		out[key] = cloneValue(value)
	}
	return out
}
func plistStringsContain(value any, want string) bool {
	switch items := value.(type) {
	case []any:
		for _, item := range items {
			if item == want {
				return true
			}
		}
	case []string:
		return contains(items, want)
	}
	return false
}
func researchIdentity(identity plistMap) bool {
	manifest, _ := identity["Manifest"].(map[string]any)
	for _, name := range []string{"LLB", "iBSS", "iBEC"} {
		entry, _ := manifest[name].(map[string]any)
		info, _ := entry["Info"].(map[string]any)
		filename, _ := info["Path"].(string)
		if filename == "" {
			continue
		}
		parts := strings.Split(path.Base(filename), ".")
		if len(parts) == 4 {
			return strings.Contains(parts[2], "RESEARCH")
		}
	}
	info, _ := identity["Info"].(map[string]any)
	variant, _ := info["Variant"].(string)
	return strings.Contains(strings.ToLower(variant), "research")
}
func cloudPair(identities []plistMap, board string) (plistMap, plistMap, error) {
	var prod, research plistMap
	for _, identity := range identities {
		info, _ := identity["Info"].(map[string]any)
		if info["DeviceClass"] != board {
			continue
		}
		if researchIdentity(identity) {
			if research == nil {
				research = identity
			}
		} else if prod == nil {
			prod = identity
		}
	}
	if prod == nil || research == nil {
		return nil, nil, fmt.Errorf("PCC 缺少 %s production/research identity", board)
	}
	return prod, research, nil
}
func manifestEntry(identity plistMap, name string) (plistMap, error) {
	manifest, _ := identity["Manifest"].(map[string]any)
	entry, ok := manifest[name].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("恢复 identity 缺少 %s", name)
	}
	info, _ := entry["Info"].(map[string]any)
	filename, _ := info["Path"].(string)
	if filename == "" {
		return nil, fmt.Errorf("恢复组件 %s 没有文件路径", name)
	}
	if err := safeArchiveName(filename); err != nil {
		return nil, err
	}
	return cloneMap(entry), nil
}
func hybridRestore(phone, cloud plistMap) (plistMap, error) {
	phoneDevices, err := mapList(phone["DeviceMap"])
	if err != nil {
		return nil, err
	}
	cloudDevices, err := mapList(cloud["DeviceMap"])
	if err != nil {
		return nil, err
	}
	var selected plistMap
	for _, device := range phoneDevices {
		if strings.EqualFold(fmt.Sprint(device["BoardConfig"]), "d47ap") {
			selected = device
			break
		}
	}
	if selected == nil {
		return nil, errors.New("Restore.plist 缺少 d47ap 机型")
	}
	devices := []any{cloneMap(selected)}
	for _, device := range cloudDevices {
		if device["BoardConfig"] == "vphone600ap" || device["BoardConfig"] == "vresearch101ap" {
			devices = append(devices, cloneMap(device))
		}
	}
	phoneIDs, ok := phone["SupportedProductTypeIDs"].(map[string]any)
	if !ok {
		return nil, errors.New("iPhone Restore 缺少 USB 类型")
	}
	cloudIDs, ok := cloud["SupportedProductTypeIDs"].(map[string]any)
	if !ok {
		return nil, errors.New("PCC Restore 缺少 USB 类型")
	}
	merged := plistMap{}
	for _, key := range []string{"DFU", "Recovery"} {
		a, _ := phoneIDs[key].([]any)
		b, _ := cloudIDs[key].([]any)
		merged[key] = append(append([]any{}, a...), b...)
	}
	a, _ := phone["SupportedProductTypes"].([]any)
	b, _ := cloud["SupportedProductTypes"].([]any)
	filesystems, ok := phone["SystemRestoreImageFileSystems"]
	if !ok {
		return nil, errors.New("iPhone Restore 缺少系统文件系统")
	}
	restore := plistMap{"DeviceMap": devices, "SupportedProductTypeIDs": merged, "SupportedProductTypes": append(append([]any{}, a...), b...), "SystemRestoreImageFileSystems": cloneValue(filesystems)}
	for _, key := range []string{"ProductBuildVersion", "ProductVersion"} {
		value, ok := cloud[key]
		if !ok {
			return nil, fmt.Errorf("PCC Restore 缺少 %s", key)
		}
		restore[key] = value
	}
	return restore, nil
}
