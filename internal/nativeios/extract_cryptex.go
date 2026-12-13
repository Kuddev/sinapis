package nativeios

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/klauspost/compress/zstd"
)

type CryptexExtractionOptions struct {
	Kind, Image, SHA256, Helper, Output, BaseManifest, ReplaceLink string
	Stream, Zstd                                                   bool
}

type CryptexExtractionResult struct {
	Volume      string `json:"volume,omitempty"`
	Manifest    string `json:"manifest"`
	Record      string `json:"record"`
	Files       int    `json:"files"`
	Bytes       int64  `json:"bytes"`
	StoredBytes int64  `json:"stored_bytes,omitempty"`
	Directories int    `json:"directories"`
	Aliases     int    `json:"aliases"`
}

type cryptexVolume struct {
	target, digest         string
	rawBytes, contentBytes int64
	files                  int
}

// Raw APFS produced by unpacking the pinned 23G90 SystemOS AEA with ipsw
// v3.1.758. The container and the raw volume have distinct digests.
const systemOS23G90SHA256 = "d25e57ed80c689ddc2ccc5d00be36745af6bd7accf54bc1eb98513c5eef43963"

func (o CryptexExtractionOptions) volume() (cryptexVolume, error) {
	digest := strings.ToLower(o.SHA256)
	switch o.Kind {
	case "app":
		app := cryptex23G90().AppOS
		if digest != "" && digest != app.SHA256 {
			return cryptexVolume{}, errors.New("AppOS SHA-256 与 23G90 原件不符")
		}
		return cryptexVolume{"/mnt1/System/Cryptexes/App", app.SHA256, app.Bytes, 12175619, 1097}, nil
	case "system":
		if digest != "" && digest != systemOS23G90SHA256 {
			return cryptexVolume{}, errors.New("SystemOS SHA-256 与 23G90 已解包 APFS 镜像不符")
		}
		return cryptexVolume{systemOSRoot, systemOS23G90SHA256, 5253365760, 6372213920, 2100}, nil
	default:
		return cryptexVolume{}, errors.New("Cryptex 类型必须为 app 或 system")
	}
}

func (v cryptexVolume) verify(ctx context.Context, image string) error {
	info, err := os.Lstat(image)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != v.rawBytes {
		return fmt.Errorf("需要 %d 字节的原始 APFS 镜像", v.rawBytes)
	}
	n, digest, err := digestFile(ctx, image)
	if err != nil {
		return err
	}
	if n != v.rawBytes || digest != v.digest {
		return errors.New("Cryptex 镜像 SHA-256 不符")
	}
	return nil
}

// ExtractCryptex adds a read-only 23G90 volume to a new bulk manifest.
// Existing payload sources stay in place, including multi-gigabyte caches.
func ExtractCryptex(ctx context.Context, o CryptexExtractionOptions) (CryptexExtractionResult, error) {
	var empty CryptexExtractionResult
	v, err := o.volume()
	if err != nil {
		return empty, err
	}
	if o.Stream && o.Zstd {
		return empty, errors.New("--zstd 与 --stream 不能同时使用")
	}
	if !absolute(o.Helper) || !absolute(o.Image) || !absolute(o.Output) ||
		!utf8.ValidString(o.ReplaceLink) || len(o.ReplaceLink) > 4096 || strings.ContainsAny(o.ReplaceLink, "\x00\r\n") {
		return empty, errors.New("Cryptex 需要绝对路径和有效的原链接目标")
	}
	if _, err := os.Lstat(o.Output); !errors.Is(err, os.ErrNotExist) {
		return empty, errors.New("Cryptex 输出必须为新文件")
	}
	dir := filepath.Dir(o.Output)
	p, err := readBulkManifest(dir, o.BaseManifest)
	if err != nil {
		return empty, err
	}
	if err := v.verify(ctx, o.Image); err != nil {
		return empty, err
	}
	space := uint64(16 << 20)
	if !o.Stream && !o.Zstd {
		space += uint64(v.contentBytes)
	}
	if err := host.RequireDiskBytes(dir, space); err != nil {
		return empty, err
	}
	stage, err := os.MkdirTemp(dir, "cryptex-"+o.Kind+"-")
	if err != nil {
		return empty, err
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stage)
		}
	}()
	image := o.Image
	var volume string
	if o.Stream {
		volume = filepath.Join(stage, "volume.apfs")
		if err := os.Link(image, volume); err != nil {
			return empty, fmt.Errorf("流式清单须与镜像位于支持硬链接的同一分区：%w", err)
		}
		image = volume
	}
	img, err := iosbuild.OpenAPFSImage(ctx, o.Helper, image, false)
	if err != nil {
		return empty, err
	}
	previous := len(p.Files)
	dirs, aliases := len(p.Directories), len(p.Aliases)
	modes, copyErr := v.extract(ctx, img, stage, &p, o)
	if err := errors.Join(copyErr, img.Close()); err != nil {
		return empty, err
	}
	if err := v.verify(ctx, image); err != nil {
		return empty, err
	}
	// Streamed entries were hashed directly from the verified source above.
	// Recheck prior sources and any newly materialized files before publication.
	verify := p
	if o.Stream {
		verify.Files = p.Files[:previous]
	}
	if len(verify.Files) != 0 {
		if err := checkPayloadSources(ctx, dir, verify, o.Helper); err != nil {
			return empty, err
		}
	}
	record := filepath.Join(stage, "source.json")
	if err := writeJSON(record, struct {
		ImageSHA256    string            `json:"image_sha256"`
		DirectoryModes map[string]uint32 `json:"directory_modes"`
	}{v.digest, modes}); err != nil {
		return empty, err
	}
	if err := publishBulkManifest(ctx, stage, o.Output, p); err != nil {
		return empty, err
	}
	published = true
	var stored int64
	if o.Zstd {
		for _, f := range p.Files[previous:] {
			if f.ZstdBytes > 0 {
				stored += f.ZstdBytes
			} else {
				stored += f.Bytes
			}
		}
	}
	return CryptexExtractionResult{Manifest: o.Output, Record: record, Volume: volume, Files: len(p.Files) - previous,
		Bytes: v.contentBytes, StoredBytes: stored, Directories: len(p.Directories) - dirs, Aliases: len(p.Aliases) - aliases}, nil
}

type cryptexReader interface {
	ReadDir(context.Context, string) ([]iosbuild.RemoteFile, error)
	Readlink(context.Context, string) (string, error)
	ReadFile(context.Context, string, io.Writer, int64) (int64, error)
}

// Compressed size isn't known in advance. Reserve space for the next chunk
// plus metadata rather than the full uncompressed volume.
type cryptexOutput struct {
	dir       string
	file      *os.File
	remaining int
}

func (w *cryptexOutput) Write(p []byte) (int, error) {
	if len(p) > w.remaining {
		w.remaining = max(16<<20, len(p))
		if err := host.RequireDiskBytes(w.dir, uint64(w.remaining)+(16<<20)); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	w.remaining -= n
	return n, err
}

func (v cryptexVolume) extract(ctx context.Context, img cryptexReader, stage string, p *InstallPayload, o CryptexExtractionOptions) (map[string]uint32, error) {
	first := len(p.Files)
	modes, err := v.plan(ctx, img, filepath.Base(stage), p, o.ReplaceLink)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var encoder *zstd.Encoder
	destFile := &cryptexOutput{dir: stage}
	if o.Zstd {
		encoder, err = zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(2<<20), zstd.WithEncoderCRC(true))
		if err != nil {
			return nil, err
		}
	}
	for i := first; i < len(p.Files); i++ {
		f := &p.Files[i]
		member := strings.TrimPrefix(f.Target, v.target)
		h := sha256.New()
		var dest io.Writer = h
		var out *os.File
		compress := o.Zstd && f.Bytes >= 64<<10
		if o.Stream {
			f.Source = path.Join(filepath.Base(stage), "volume.apfs")
			f.APFSPath = member
		} else {
			out, err = root.OpenFile(path.Base(f.Source), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return nil, err
			}
			var sink io.Writer = out
			if o.Zstd {
				destFile.file = out
				sink = destFile
				if compress {
					encoder.Reset(sink)
					sink = encoder
				}
			}
			dest = io.MultiWriter(sink, h)
		}
		n, readErr := img.ReadFile(ctx, member, dest, f.Bytes)
		if compress {
			readErr = errors.Join(readErr, encoder.Close())
			if readErr == nil {
				f.ZstdBytes, readErr = out.Seek(0, io.SeekCurrent)
			}
		}
		if out != nil {
			readErr = errors.Join(readErr, out.Sync(), out.Close())
		}
		if readErr != nil {
			return nil, fmt.Errorf("读取 %s: %w", f.Target, readErr)
		}
		if n != f.Bytes {
			return nil, fmt.Errorf("Cryptex 文件长度已变化：%s", f.Target)
		}
		f.SHA256 = hex.EncodeToString(h.Sum(nil))
	}
	return modes, nil
}

func (v cryptexVolume) plan(ctx context.Context, img cryptexReader, sourceDir string, p *InstallPayload, replace string) (map[string]uint32, error) {
	p.Directories = append(p.Directories, GuestDirectory{Path: v.target, ReplaceSymlinkTarget: replace})
	modes := make(map[string]uint32)
	first := len(p.Files)
	var total int64
	var walk func(string, int) error
	walk = func(name string, depth int) error {
		if depth > 64 || len(modes) > 16384 {
			return errors.New("Cryptex 目录或链接过多")
		}
		children, err := img.ReadDir(ctx, name)
		if err != nil {
			return err
		}
		for _, entry := range children {
			if err := ctx.Err(); err != nil {
				return err
			}
			child := path.Join(name, entry.Name)
			target := path.Join(v.target, child)
			if len(target) > 4096 || !strings.HasPrefix(target, v.target+"/") {
				return errors.New("无效的 Cryptex 路径")
			}
			switch entry.Mode & 0170000 {
			case 0040000:
				modes[target] = entry.Mode & 07777
				p.Directories = append(p.Directories, GuestDirectory{Path: target})
				if err := walk(child, depth+1); err != nil {
					return err
				}
			case 0120000:
				link, err := img.Readlink(ctx, child)
				if err != nil {
					return err
				}
				if !utf8.ValidString(link) || len(link) >= 4096 || len(p.Aliases) >= 65536 {
					return errors.New("无效的 Cryptex 链接")
				}
				p.Aliases = append(p.Aliases, GuestAlias{Path: target, Target: link})
			case 0100000:
				if len(p.Files)-first >= v.files || entry.Size > uint64(v.contentBytes-total) {
					return errors.New("Cryptex 文件数或大小超出 23G90 范围")
				}
				total += int64(entry.Size)
				source := path.Join(sourceDir, fmt.Sprintf("%05d", len(p.Files)-first))
				p.Files = append(p.Files, iosbuild.GuestFile{Source: source, Target: target,
					Bytes: int64(entry.Size), Mode: entry.Mode & 07777})
			default:
				return fmt.Errorf("不支持的 Cryptex 文件类型：%s", child)
			}
		}
		return nil
	}
	if err := walk("/", 0); err != nil {
		return nil, err
	}
	if len(p.Files)-first != v.files || total != v.contentBytes {
		return nil, fmt.Errorf("Cryptex 文件集不完整：%d 个文件，%d 字节", len(p.Files)-first, total)
	}
	if v.target == systemOSRoot {
		if err := addSystemDyldAliases(p); err != nil {
			return nil, err
		}
	}
	if err := checkPayloadLayout(*p); err != nil {
		return nil, err
	}
	return modes, nil
}

func addSystemDyldAliases(p *InstallPayload) error {
	for _, want := range systemDyldAliases {
		parent := path.Dir(want.Path)
		// Both installers create ancestors recursively. Keep an existing
		// parent's replacement policy and put new parents before children.
		i := slices.IndexFunc(p.Directories, func(d GuestDirectory) bool {
			return d.Path == parent || strings.HasPrefix(d.Path, parent+"/")
		})
		if i < 0 {
			p.Directories = append(p.Directories, GuestDirectory{Path: parent})
		} else if p.Directories[i].Path != parent {
			p.Directories = slices.Insert(p.Directories, i, GuestDirectory{Path: parent})
		}
		j := slices.IndexFunc(p.Aliases, func(a GuestAlias) bool { return a.Path == want.Path })
		if j < 0 {
			p.Aliases = append(p.Aliases, want)
		} else if p.Aliases[j].Target != want.Target {
			return fmt.Errorf("SystemOS dyld alias conflicts with existing target: %s", want.Path)
		}
	}
	return nil
}
