package nativeios

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Kuddev/sinapis/internal/iosbuild"
	"howett.net/plist"
)

func inspectTree(directory, product, board string) (iosbuild.FirmwareInfo, error) {
	return inspectTreeManifest(directory, "BuildManifest.plist", product, board)
}

func inspectTreeManifest(directory, name, product, board string) (iosbuild.FirmwareInfo, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return iosbuild.FirmwareInfo{}, err
	}
	defer root.Close()
	manifest, err := readTreeManifest(root, name)
	if err != nil {
		return iosbuild.FirmwareInfo{}, err
	}
	return manifest.firmwareInfo(product, board)
}

type treeManifest struct {
	ProductVersion, ProductBuildVersion string
	SupportedProductTypes               []string
	BuildIdentities                     []struct {
		Info     struct{ DeviceClass string }
		Manifest struct {
			RestoreRamDisk struct{ Info struct{ Path string } }
		}
	}
}

func readTreeManifest(root *os.Root, name string) (treeManifest, error) {
	var manifest treeManifest
	data, err := readGuestOriginal(root, name, 16<<20)
	if err != nil {
		return manifest, err
	}
	_, err = plist.Unmarshal(data, &manifest)
	return manifest, err
}

func (manifest treeManifest) firmwareInfo(product, board string) (iosbuild.FirmwareInfo, error) {
	var info iosbuild.FirmwareInfo
	info.Version, info.Build, info.Products = manifest.ProductVersion, manifest.ProductBuildVersion, manifest.SupportedProductTypes
	for _, identity := range manifest.BuildIdentities {
		info.Boards = append(info.Boards, identity.Info.DeviceClass)
	}
	contains := func(values []string, want string) bool {
		for _, value := range values {
			if value == want {
				return true
			}
		}
		return false
	}
	if info.Version == "" || info.Build == "" || len(info.Products) == 0 || (product != "" && !contains(info.Products, product)) || (board != "" && !contains(info.Boards, board)) {
		return info, errors.New("extracted IPSW identity does not match the selected firmware")
	}
	return info, nil
}

func treeDigest(ctx context.Context, directory string) (int64, string, error) {
	info, err := os.Lstat(directory)
	if err != nil {
		return 0, "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return 0, "", errors.New("extracted firmware must be an ordinary directory")
	}
	var files []iosbuild.RemoteExtractedFile
	err = filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return errors.New("extracted firmware contains a nonregular entry")
		}
		rel, err := filepath.Rel(directory, path)
		if err != nil {
			return err
		}
		for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
			if part == "" || strings.ContainsAny(part, "\\:\x00") || strings.TrimRight(part, ". ") != part {
				return errors.New("unsafe extracted firmware name")
			}
		}
		files = append(files, iosbuild.RemoteExtractedFile{Name: rel, Path: path})
		if len(files) > 65536 {
			return errors.New("too many extracted firmware entries")
		}
		return nil
	})
	if err != nil {
		return 0, "", err
	}
	if err := hashTreeFiles(ctx, files); err != nil {
		return 0, "", err
	}
	n, hash := digestTreeFiles(files)
	return n, hash, nil
}

// Overlap long OS and Cryptex reads without opening the entire tree at once.
// A worker owns its file until the digest is complete; only then can we sort.
func hashTreeFiles(ctx context.Context, files []iosbuild.RemoteExtractedFile) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var next atomic.Uint32
	var wg sync.WaitGroup
	for range min(2, len(files)) {
		wg.Go(func() {
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= len(files) {
					return
				}
				n, hash, err := digestFile(ctx, files[i].Path)
				if err != nil {
					cancel(err)
					return
				}
				files[i].Bytes, files[i].SHA256 = n, hash
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

func digestTreeFiles(files []iosbuild.RemoteExtractedFile) (int64, string) {
	// Preserve the existing checkpoint order: sort native paths first,
	// then convert to slashes in the digest, including on Windows.
	for i := range files {
		files[i].Name = filepath.FromSlash(files[i].Name)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	h := sha256.New()
	var total int64
	for _, f := range files {
		total += f.Bytes
		fmt.Fprintf(h, "%s\x00%d\x00%s\n", filepath.ToSlash(f.Name), f.Bytes, f.SHA256)
	}
	return total, hex.EncodeToString(h.Sum(nil))
}

func copyComponent(ctx context.Context, source, destination string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	stat, err := in.Stat()
	if err != nil {
		return err
	}
	if !stat.Mode().IsRegular() || stat.Size() > 64<<20 {
		return errors.New("invalid VM component")
	}
	out, err := os.CreateTemp(filepath.Dir(destination), ".component-")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	buf := make([]byte, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			out.Close()
			return err
		}
		n, err := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				return werr
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			out.Close()
			return err
		}
	}
	if err = out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	return replace(out.Name(), destination)
}
