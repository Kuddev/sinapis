package nativemacos

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/rangezip"
)

// IPSW is a read-only index pinned to a local file or a strong remote ETag.
type IPSW struct {
	Info    FirmwareInfo
	product string
	source  *rangezip.Source
	local   *os.File
	stat    os.FileInfo
	images  map[Component]Image
}

type RemoteIPSW = IPSW

func OpenLocalIPSW(ctx context.Context, filename, product, behavior string) (*IPSW, error) {
	f, st, err := openRegular(filename)
	if err != nil {
		return nil, err
	}
	r := &IPSW{local: f, stat: st}
	if err := r.index(ctx, product, behavior); err != nil {
		f.Close()
		return nil, err
	}
	return r, nil
}

func (r *IPSW) Close() error {
	if r.local != nil {
		return r.local.Close()
	}
	return nil
}

// AEA-wrapped images are returned as stored, without decryption.
func OpenRemoteIPSW(ctx context.Context, client *http.Client, url, product, behavior string) (*RemoteIPSW, error) {
	board := macBoards[product]
	if board == "" || (behavior != "Erase" && behavior != "Update") {
		return nil, errors.New("必须指定 Apple Silicon Mac 机型及 Erase 或 Update 恢复方式")
	}
	source, err := rangezip.Open(ctx, client, url, true)
	if err != nil {
		return nil, err
	}
	r := &IPSW{source: source}
	if err := r.index(ctx, product, behavior); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *IPSW) directory(ctx context.Context) (*zip.Reader, int64, error) {
	if r.source != nil {
		source := r.source.WithContext(ctx)
		z, err := readDirectory(ctx, source, source.Size())
		if err == nil {
			source.StreamEntries(z)
		}
		return z, source.Size(), err
	}
	if err := r.unchanged(); err != nil {
		return nil, 0, err
	}
	z, err := readDirectory(ctx, r.local, r.stat.Size())
	return z, r.stat.Size(), err
}

func (r *IPSW) unchanged() error {
	if r.local == nil {
		return nil
	}
	now, err := r.local.Stat()
	if err != nil {
		return err
	}
	if now.Size() != r.stat.Size() || !now.ModTime().Equal(r.stat.ModTime()) {
		return errors.New("本地 IPSW 已改变")
	}
	return nil
}

func (r *IPSW) index(ctx context.Context, product, behavior string) error {
	board := macBoards[product]
	if board == "" || (behavior != "Erase" && behavior != "Update") {
		return errors.New("必须指定 Apple Silicon Mac 机型及 Erase 或 Update 恢复方式")
	}
	z, size, err := r.directory(ctx)
	if err != nil {
		return err
	}
	info, ids, err := inspectDirectory(ctx, z, size, product, board)
	if err != nil {
		return err
	}
	r.Info = info
	r.product = product
	r.images, err = selectImages(z, ids, board, behavior, size)
	return err
}

func imageFile(z *zip.Reader, name string, size int64) (*zip.File, error) {
	if name == manifestName {
		return nil, zip.ErrFormat
	}
	for _, f := range z.File {
		if f.Name != name {
			continue
		}
		if !f.Mode().IsRegular() || f.Flags&1 != 0 || f.UncompressedSize64 == 0 || f.CompressedSize64 == 0 || f.CompressedSize64 > uint64(size) ||
			(f.Method != zip.Store && f.Method != zip.Deflate) || f.Method == zip.Store && f.CompressedSize64 != f.UncompressedSize64 {
			return nil, fmt.Errorf("恢复镜像条目无效 %q", name)
		}
		return f, nil
	}
	return nil, fmt.Errorf("IPSW 缺少恢复镜像 %q", name)
}

func (r *IPSW) Image(kind Component) (Image, bool) {
	image, ok := r.images[kind]
	return image, ok
}

func (r *IPSW) entry(ctx context.Context, image Image) (*zip.File, int64, error) {
	z, size, err := r.directory(ctx)
	if err != nil {
		return nil, 0, err
	}
	f, err := imageFile(z, image.Name, size)
	if err != nil {
		return nil, 0, err
	}
	if f.UncompressedSize64 != uint64(image.Bytes) || f.CRC32 != image.CRC32 || f.Method != image.Method || int64(f.CompressedSize64) != image.CompressedBytes {
		return nil, 0, zip.ErrFormat
	}
	off, err := f.DataOffset()
	if err != nil {
		return nil, 0, err
	}
	if off < 0 || off > size-image.CompressedBytes {
		return nil, 0, zip.ErrFormat
	}
	return f, off, nil
}

func (r *IPSW) validate(kind Component, expected string) (Image, error) {
	image, ok := r.Image(kind)
	if !ok {
		return Image{}, fmt.Errorf("没有 %s 对应的恢复组件", kind)
	}
	if expected != "" {
		raw, err := hex.DecodeString(expected)
		if err != nil || len(raw) != sha256.Size {
			return Image{}, errors.New("恢复镜像 SHA-256 无效")
		}
	}
	return image, nil
}

// Stream verifies expanded length, ZIP CRC, manifest digest and optional trusted SHA-256.
// The caller must discard any output on failure.
func (r *IPSW) Stream(ctx context.Context, kind Component, dst io.Writer, expectedSHA256 string) (string, error) {
	image, err := r.validate(kind, expectedSHA256)
	if err != nil {
		return "", err
	}
	if dst == nil {
		return "", errors.New("恢复镜像输出无效")
	}
	f, _, err := r.entry(ctx, image)
	if err != nil {
		return "", err
	}
	stream, err := f.Open()
	if err != nil {
		return "", err
	}
	defer stream.Close()
	return r.verifyStream(ctx, image, stream, dst, expectedSHA256)
}

func (r *IPSW) verifyStream(ctx context.Context, image Image, stream io.Reader, dst io.Writer, expectedSHA256 string) (string, error) {
	sum, crc := sha256.New(), crc32.NewIEEE()
	writer := io.MultiWriter(dst, sum, crc)
	manifestHash := sum
	if len(image.ManifestDigest) == sha512.Size384*2 {
		manifestHash = sha512.New384()
		writer = io.MultiWriter(writer, manifestHash)
	}
	var written int64
	buf := make([]byte, 128<<10)
	var restore hash.Hash
	if image.RestoreType != "" {
		// Hash the alternate four-byte IA5String in the IM4P header without
		// modifying the output, ZIP checksum or primary digest.
		const header = 18
		if image.Bytes < header {
			return "", zip.ErrFormat
		}
		if _, err := io.ReadFull(stream, buf[:header]); err != nil {
			return "", err
		}
		at, err := im4pType(buf[:header], image)
		if err != nil {
			return "", err
		}
		restore = sha512.New384()
		restore.Write(buf[:at])
		restore.Write([]byte(image.RestoreType))
		restore.Write(buf[at+4 : header])
		if _, err := writer.Write(buf[:header]); err != nil {
			return "", err
		}
		writer = io.MultiWriter(writer, restore)
		written = header
	}
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := stream.Read(buf)
		if n > 0 {
			if int64(n) > image.Bytes-written {
				return "", zip.ErrFormat
			}
			if _, werr := writer.Write(buf[:n]); werr != nil {
				return "", werr
			}
			written += int64(n)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if written != image.Bytes || crc.Sum32() != image.CRC32 {
		return "", zip.ErrChecksum
	}
	if err := r.unchanged(); err != nil {
		return "", err
	}
	if image.ManifestDigest != "" && hex.EncodeToString(manifestHash.Sum(nil)) != image.ManifestDigest {
		return "", fmt.Errorf("%s 的 BuildManifest 摘要不符", image.Name)
	}
	if restore != nil && hex.EncodeToString(restore.Sum(nil)) != image.RestoreDigest {
		return "", fmt.Errorf("%s 的恢复别名摘要不符", image.Name)
	}
	digest := hex.EncodeToString(sum.Sum(nil))
	if expectedSHA256 != "" && !strings.EqualFold(digest, expectedSHA256) {
		return "", errors.New("恢复镜像 SHA-256 不符")
	}
	return digest, nil
}

func im4pType(b []byte, image Image) (int, error) {
	if len(b) < 18 || b[0] != 0x30 {
		return 0, zip.ErrFormat
	}
	start, n := 2, int64(b[1])
	if n >= 128 {
		width := int(n & 127)
		if width == 0 || width > 4 {
			return 0, zip.ErrFormat
		}
		n = int64(bigNumber(b[2 : 2+width]))
		start += width
	}
	if n != image.Bytes-int64(start) || string(b[start:start+8]) != "\x16\x04IM4P\x16\x04" {
		return 0, zip.ErrFormat
	}
	at := start + 8
	orig := string(b[at : at+4])
	if !(orig == "dtre" && image.RestoreType == "rdtr" || orig == "krnl" && image.RestoreType == "rkrn") {
		return 0, zip.ErrFormat
	}
	return at, nil
}

// Extract publishes only verified images, without replacing an existing path.
func (r *IPSW) Extract(ctx context.Context, kind Component, target, expectedSHA256 string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(target), ".restore-*.part")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	digest, err := r.Stream(ctx, kind, file, expectedSHA256)
	if err != nil {
		return "", err
	}
	if err := errors.Join(file.Sync(), file.Close(), ctx.Err()); err != nil {
		return "", err
	}
	if err := os.Link(file.Name(), target); err != nil {
		return "", err
	}
	return digest, nil
}
