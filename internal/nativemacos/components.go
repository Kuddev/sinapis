package nativemacos

import (
	"archive/zip"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"strings"
)

type Component string

const (
	SystemImage        Component = "OS"
	RestoreRamDisk     Component = "RestoreRamDisk"
	KernelCache        Component = "KernelCache"
	RestoreKernelCache Component = "RestoreKernelCache"
	DeviceTree         Component = "DeviceTree"
	RestoreDeviceTree  Component = "RestoreDeviceTree"
	AVB                Component = "AVB"
	AuxKC              Component = "AuxKC"
	BaseSystem         Component = "BaseSystem"
	BaseSystemVolume   Component = "BaseSystemVolume"
	SystemVolume       Component = "SystemVolume"
	CanonicalMetadata  Component = "Ap,SystemVolumeCanonicalMetadata"
)

// Only explicit manifest keys can select files. AVB and AuxKC may be absent.
func componentKey(key string) Component {
	switch Component(key) {
	case SystemImage, RestoreRamDisk, KernelCache, RestoreKernelCache, DeviceTree, RestoreDeviceTree, AVB, AuxKC,
		BaseSystem, BaseSystemVolume, SystemVolume, CanonicalMetadata, "iBoot", "iBEC", "iBSS", "LLB",
		"Ap,BaseSystemTrustCache", "StaticTrustCache", "RestoreTrustCache",
		"Cryptex1,SystemOS", "Cryptex1,SystemVolume", "Cryptex1,SystemTrustCache",
		"Cryptex1,AppOS", "Cryptex1,AppVolume", "Cryptex1,AppTrustCache":
		return Component(key)
	case "Ap,AVB":
		return AVB
	case "Ap,AuxKC", "AuxiliaryKernelCache":
		return AuxKC
	}
	return ""
}

type componentRef struct{ path, digest, payloadType string }

func (id *identity) add(kind Component, ref componentRef) error {
	if id.images == nil {
		id.images = make(map[Component]componentRef)
	}
	if _, ok := id.images[kind]; ok {
		return errManifest
	}
	id.images[kind] = ref
	return nil
}

type Image struct {
	Name                   string
	Bytes, CompressedBytes int64
	Method                 uint16
	CRC32                  uint32
	// ManifestDigest is hex SHA-256 or SHA-384 when supplied by BuildManifest.
	ManifestDigest string
	// A restore alias can hash a different IM4P type for the same ZIP bytes.
	RestoreType, RestoreDigest string
}

func selectImages(z *zip.Reader, ids []identity, board, behavior string, size int64) (map[Component]Image, error) {
	var selected map[Component]componentRef
	for _, id := range ids {
		if id.board != board || id.behavior != behavior || id.images[SystemImage].path == "" || id.images[RestoreRamDisk].path == "" {
			continue
		}
		if selected != nil && !maps.Equal(selected, id.images) {
			return nil, errors.New("恢复身份对应多组组件")
		}
		selected = id.images
	}
	if selected == nil || selected[SystemImage].path == selected[RestoreRamDisk].path {
		return nil, fmt.Errorf("没有 %s %s 对应的完整恢复镜像", board, behavior)
	}
	out := make(map[Component]Image)
	paths := make(map[string]Component)
	aliases := map[Component]Component{RestoreKernelCache: KernelCache, RestoreDeviceTree: DeviceTree}
	for kind, ref := range selected {
		if ref.path == "" {
			continue
		}
		if len(ref.digest) != 0 && len(ref.digest) != sha256.Size && len(ref.digest) != sha512.Size384 {
			return nil, fmt.Errorf("%s 的清单摘要长度无效", kind)
		}
		switch kind {
		case SystemImage, RestoreRamDisk, BaseSystem, "Cryptex1,SystemOS", "Cryptex1,AppOS":
			if !strings.HasSuffix(ref.path, ".dmg") && !strings.HasSuffix(ref.path, ".dmg.aea") {
				return nil, fmt.Errorf("%s 恢复镜像路径无效 %q", kind, ref.path)
			}
		}
		if base := aliases[kind]; base != "" && selected[base].path == ref.path {
			continue
		}
		if prior, ok := paths[ref.path]; ok {
			return nil, fmt.Errorf("组件 %s 与 %s 的路径冲突", prior, kind)
		}
		paths[ref.path] = kind
		f, err := imageFile(z, ref.path, size)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", kind, err)
		}
		out[kind] = Image{Name: ref.path, Bytes: int64(f.UncompressedSize64), CompressedBytes: int64(f.CompressedSize64), Method: f.Method, CRC32: f.CRC32, ManifestDigest: hex.EncodeToString([]byte(ref.digest))}
	}
	for alias, base := range aliases {
		ref := selected[alias]
		if ref.path == "" || ref.path != selected[base].path {
			continue
		}
		img := out[base]
		if selected[base].digest != ref.digest {
			want := "rdtr"
			if base == KernelCache {
				want = "rkrn"
			}
			if ref.payloadType != want || len(ref.digest) != sha512.Size384 || len(selected[base].digest) != sha512.Size384 {
				return nil, fmt.Errorf("%s 恢复别名的类型或摘要无效", alias)
			}
			img.RestoreType = want
			img.RestoreDigest = hex.EncodeToString([]byte(ref.digest))
		}
		out[alias], out[base] = img, img
	}
	return out, nil
}

type Payload struct {
	Component Component
	Image
}

type BootPlan struct {
	RootFS   Image
	Payloads []Payload
}

// BootPlan leaves the root filesystem as metadata unless OS is requested.
// Explicit selections are strict. Defaults include only boot files and
// companion metadata for the selected restore identity.
func (r *IPSW) BootPlan(want ...Component) (BootPlan, error) {
	if len(want) == 0 {
		want = []Component{KernelCache, DeviceTree, BaseSystem, RestoreRamDisk}
		for _, k := range []Component{AVB, AuxKC, RestoreKernelCache, RestoreDeviceTree, "iBoot", "LLB", "iBSS", "iBEC", "RestoreTrustCache", "Ap,BaseSystemTrustCache", BaseSystemVolume, SystemVolume, "StaticTrustCache"} {
			if _, ok := r.Image(k); ok {
				want = append(want, k)
			}
		}
	}
	plan := BootPlan{RootFS: r.images[SystemImage]}
	seen := map[string]bool{}
	for _, kind := range want {
		img, ok := r.Image(kind)
		if !ok {
			return BootPlan{}, fmt.Errorf("所选恢复身份没有独立的 %s 组件", kind)
		}
		if !seen[img.Name] {
			plan.Payloads = append(plan.Payloads, Payload{kind, img})
			seen[img.Name] = true
		}
	}
	return plan, nil
}
