package nativeios

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/iosbuild"
)

type streamVolume struct {
	volume cryptexVolume
	source string
	files  int
	bytes  int64
}

func payloadVolumes(p InstallPayload, helper string) (map[string]*streamVolume, error) {
	groups := map[string]*streamVolume{}
	pins := cryptex23G90()
	for _, f := range p.Files {
		if f.APFSPath == "" {
			continue
		}
		if f.ZstdBytes != 0 {
			return nil, errors.New("同一文件不能同时指定流式镜像和压缩来源")
		}
		if !absolute(helper) {
			return nil, errors.New("镜像流式安装需要已配置的 APFS 助手")
		}
		if p.Schema != 1 || p.Model != pins.Model || p.Version != pins.Version || p.Build != pins.Build {
			return nil, errors.New("不支持该版本的 APFS 流式文件集")
		}
		parent, name, _ := strings.Cut(f.Source, "/")
		group, ok := strings.CutPrefix(parent, "cryptex-")
		kind, suffix, _ := strings.Cut(group, "-")
		if !ok || suffix == "" || strings.Trim(suffix, "0123456789") != "" || name != "volume.apfs" {
			return nil, fmt.Errorf("无效的 APFS 来源：%s", f.Source)
		}
		g := groups[kind]
		if g == nil {
			v, err := (CryptexExtractionOptions{Kind: kind}).volume()
			if err != nil {
				return nil, err
			}
			g = &streamVolume{volume: v, source: f.Source}
			groups[kind] = g
		}
		if f.Source != g.source || !strings.HasPrefix(f.APFSPath, "/") || f.Target != g.volume.target+f.APFSPath ||
			!iosbuild.ValidGuestTarget(f.Target) || f.Bytes < 0 || f.Bytes > g.volume.contentBytes-g.bytes {
			return nil, fmt.Errorf("APFS 文件与安装目标不符：%s", f.Target)
		}
		g.files++
		g.bytes += f.Bytes
	}
	for _, g := range groups {
		if g.files != g.volume.files || g.bytes != g.volume.contentBytes {
			return nil, errors.New("流式 Cryptex 文件集不完整")
		}
	}
	return groups, nil
}

// Only a version-pinned Cryptex may supply image members. The helper is a
// trusted task input, never a path supplied by a guest or payload manifest.
func openPayloadSources(ctx context.Context, dir string, p InstallPayload, helper string) (*iosbuild.GuestSources, error) {
	groups, err := payloadVolumes(p, helper)
	if err != nil {
		return nil, err
	}
	s, err := iosbuild.OpenGuestSources(dir)
	if err != nil {
		return nil, err
	}
	if err := attachVolumes(ctx, s, groups, dir, helper); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func attachVolumes(ctx context.Context, s *iosbuild.GuestSources, groups map[string]*streamVolume, dir, helper string) error {
	for _, g := range groups {
		image := filepath.Join(dir, filepath.FromSlash(g.source))
		parent, err := os.Lstat(filepath.Dir(image))
		if err != nil || !parent.IsDir() {
			return errors.New("流式 Cryptex 必须位于清单旁的普通目录")
		}
		if err := g.volume.verify(ctx, image); err != nil {
			return err
		}
		img, err := iosbuild.OpenAPFSImage(ctx, helper, image, false)
		if err != nil {
			return err
		}
		s.Images[g.source] = img
	}
	return nil
}

func checkPayloadSources(ctx context.Context, dir string, p InstallPayload, helper string) error {
	s, err := openPayloadSources(ctx, dir, p, helper)
	if err != nil {
		return err
	}
	return errors.Join(s.Check(ctx, p.Files), s.Close())
}
