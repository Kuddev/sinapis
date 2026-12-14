package nativeios

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/store"
	"howett.net/plist"
)

const (
	agentTarget       = "/mnt1/usr/bin/vphoned"
	agentRuntimeURL   = "https://github.com/Kuddev/sinapis/releases/download/guest-ios-arm64-409bcc6/vphoned"
	agentJob          = "/System/Library/LaunchDaemons/vphoned.plist"
	guestServiceCache = "mnt1/System/Library/xpc/launchd.plist"
)

type AgentStageOptions struct {
	Resources, Originals, BaseManifest, Output, APFSHelper string
}

type AgentStage struct {
	Manifest string `json:"manifest"`
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
}

type agentSource struct {
	archive, executable, job, swift guestMember
	cacheHash                       string
	sound                           []guestMember
}

func agent23G90() agentSource {
	return agentSource{
		archive:    vphoneArchive(),
		executable: guestMember{"vphoned", guest.SinapisVphonedSize, 0755, guest.SinapisVphonedSHA256},
		job:        guestMember{"vphoned.plist", 630, 0644, "e1ca8cbd6fe37bc4062a80d8d434bf4b653f42ce2b4efb5e4bb01cf23d1ea3b4"},
		swift:      guestMember{"libswiftCompatibilitySpan.dylib", 137632, 0755, "fe9be7c7823a8c3f53b5e63f7eb53dd43e22636e3a9f883030fd36fc042c5da8"},
		cacheHash:  "12ded958abb69dc40e5c60664d8e2260a6f6214b6a2a52eabc9940f2621f2119",
		sound: []guestMember{
			{"VPhoneVirtIOSound.driver/Info.plist", 1447, 0644, "3896a74fddcadf1d851003d679b8f2d8ad198964aaab05ecc875d99db04cb612"},
			{"VPhoneVirtIOSound.driver/_CodeSignature/CodeResources", 1798, 0644, "1be83a9e20587b256d76febd57d84c3670fb33df617303384fbc4318c5184faf"},
			{"VPhoneVirtIOSound.driver/VPhoneVirtIOSound", 168880, 0755, "7653d5e4d9c0d1a559fa069248c08e7034a8db2f6ab3dbf1e8e25a9a2edc7eb6"},
		},
	}
}

// StageAgent keeps the pinned release job and Swift library, but ships the
// signed Sinapis agent with its statically linked icli implementation.
func StageAgent(ctx context.Context, o AgentStageOptions) (AgentStage, error) {
	return agent23G90().stage(ctx, o)
}

// An explicit offline directory never falls back to the network or to the
// unpatched binary in the upstream zip. The same digest gates both sources.
func (s agentSource) runtime(ctx context.Context) ([]byte, error) {
	f := s.executable
	var source string
	if dir := os.Getenv("SINAPIS_IOS_GUEST_DIR"); dir != "" {
		if !absolute(dir) {
			return nil, errors.New("SINAPIS_IOS_GUEST_DIR 必须是绝对路径")
		}
		source = filepath.Join(dir, f.name)
	} else {
		cache, err := store.New("", "")
		if err != nil {
			return nil, err
		}
		defer cache.Close()
		result, err := cache.Fetch(ctx, store.Artifact{
			ID: "sinapis-vphoned", Name: f.name, URLs: []string{agentRuntimeURL}, Size: f.size, SHA256: f.sum,
		}, nil)
		if err != nil {
			return nil, fmt.Errorf("下载签名客体服务失败，可通过 SINAPIS_IOS_GUEST_DIR 提供离线包：%w", err)
		}
		source = result.Path
	}
	if err := f.verify(ctx, source); err != nil {
		return nil, err
	}
	return readSmall(source, f.size)
}

func (s agentSource) stage(ctx context.Context, o AgentStageOptions) (AgentStage, error) {
	var empty AgentStage
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if !absolute(o.Resources) || !absolute(o.Originals) || !absolute(o.Output) {
		return empty, errors.New("agent staging requires absolute input and output paths")
	}
	if _, err := os.Lstat(o.Output); !errors.Is(err, os.ErrNotExist) {
		return empty, errors.New("agent manifest must be a new file")
	}
	parent := filepath.Dir(o.Output)
	base, err := readBulkManifest(parent, o.BaseManifest)
	if err != nil {
		return empty, err
	}
	if err := s.archive.verify(ctx, o.Resources); err != nil {
		return empty, err
	}
	root, err := os.OpenRoot(o.Originals)
	if err != nil {
		return empty, err
	}
	defer root.Close()
	original, err := readGuestOriginal(root, guestServiceCache, 4<<20)
	if err != nil {
		return empty, err
	}
	hash := sha256.Sum256(original)
	if hex.EncodeToString(hash[:]) != s.cacheHash {
		return empty, errors.New("expected the original 23G90 guest service cache")
	}
	dir, err := os.MkdirTemp(parent, "guest-agent-")
	if err != nil {
		return empty, err
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(dir)
		}
	}()
	add := func(f guestMember, data []byte, target, previous string) error {
		if err := f.write(ctx, dir, data); err != nil {
			return err
		}
		base.Files = append(base.Files, iosbuild.GuestFile{
			Source: filepath.Base(dir) + "/" + f.name, Target: target, Bytes: f.size, Mode: uint32(f.mode), SHA256: f.sum, PreviousSHA256: previous,
		})
		return nil
	}
	job, err := s.job.readResource(o.Resources)
	if err != nil {
		return empty, err
	}
	if err := add(s.job, job, "/mnt1"+agentJob, ""); err != nil {
		return empty, err
	}
	cache, err := agentServiceCache(original, job)
	if err != nil {
		return empty, err
	}
	hash = sha256.Sum256(cache)
	updated := guestMember{"launchd.plist", int64(len(cache)), 0644, hex.EncodeToString(hash[:])}
	if err := add(updated, cache, "/"+guestServiceCache, s.cacheHash); err != nil {
		return empty, err
	}
	// vphoned loads @rpath/libswiftCompatibilitySpan.dylib from /usr/lib/vphone.
	const libDir = "/mnt1/usr/lib/vphone"
	base.Directories = append(base.Directories, GuestDirectory{Path: libDir})
	binary, err := s.runtime(ctx)
	if err != nil {
		return empty, err
	}
	if err := add(s.executable, binary, agentTarget, ""); err != nil {
		return empty, err
	}
	swift, err := s.swift.readResource(o.Resources)
	if err != nil {
		return empty, err
	}
	if err := add(s.swift, swift, libDir+"/"+s.swift.name, ""); err != nil {
		return empty, err
	}
	// 内核枚举 VirtIO 设备后，iOS 仍需配套 HAL 才能把音频路由到宿主。
	// 使用固定版本原件和签名，不把整份资源包解压到系统目录。
	if len(s.sound) != 0 {
		const hal = "/mnt1/System/Library/Audio/Plug-Ins/HAL/"
		if err := os.MkdirAll(filepath.Join(dir, "VPhoneVirtIOSound.driver", "_CodeSignature"), 0755); err != nil {
			return empty, err
		}
		for _, f := range s.sound {
			data, err := f.readResource(o.Resources)
			if err != nil {
				return empty, err
			}
			if err := add(f, data, hal+f.name, ""); err != nil {
				return empty, err
			}
		}
	}
	if err := checkPayloadLayout(base); err != nil {
		return empty, err
	}
	if err := checkPayloadSources(ctx, parent, base, o.APFSHelper); err != nil {
		return empty, err
	}
	if err := publishBulkManifest(ctx, dir, o.Output, base); err != nil {
		return empty, err
	}
	published = true
	result := AgentStage{Manifest: o.Output, Files: len(base.Files)}
	for _, f := range base.Files {
		result.Bytes += f.Bytes
	}
	return result, nil
}

func agentServiceCache(original, job []byte) ([]byte, error) {
	var cache, service map[string]any
	if format, err := plist.Unmarshal(original, &cache); err != nil || format != plist.BinaryFormat {
		return nil, errors.New("invalid binary guest service cache")
	}
	if _, err := plist.Unmarshal(job, &service); err != nil || service["Label"] != "com.vphone.vphoned" || !reflect.DeepEqual(service["ProgramArguments"], []any{"/usr/bin/vphoned"}) {
		return nil, errors.New("invalid guest agent job")
	}
	jobs, ok := cache["LaunchDaemons"].(map[string]any)
	if !ok || len(jobs) == 0 {
		return nil, errors.New("guest service cache lacks LaunchDaemons")
	}
	for key, v := range jobs {
		entry, _ := v.(map[string]any)
		if key == agentJob || entry["Label"] == service["Label"] {
			return nil, errors.New("guest service cache already contains this agent")
		}
	}
	jobs[agentJob] = service
	data, err := plist.Marshal(cache, plist.BinaryFormat)
	if err != nil {
		return nil, err
	}
	var check map[string]any
	if _, err := plist.Unmarshal(data, &check); err != nil || !reflect.DeepEqual(check, cache) {
		return nil, errors.New("guest service cache changed during encoding")
	}
	return data, nil
}
