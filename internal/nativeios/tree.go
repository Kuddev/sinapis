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

	"github.com/Kuddev/sinapis/internal/iosbuild"
	"howett.net/plist"
)

func inspectTree(directory, product, board string) (iosbuild.FirmwareInfo, error) {
	return inspectTreeManifest(directory, "BuildManifest.plist", product, board)
}

func inspectTreeManifest(directory, name, product, board string) (iosbuild.FirmwareInfo, error) {
	var info iosbuild.FirmwareInfo
	root, err := os.OpenRoot(directory)
	if err != nil {
		return info, err
	}
	defer root.Close()
	stat, err := root.Lstat(name)
	if err != nil {
		return info, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > 16<<20 {
		return info, errors.New("extracted BuildManifest is not a bounded regular file")
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return info, err
	}
	var manifest struct {
		ProductVersion, ProductBuildVersion string
		SupportedProductTypes               []string
		BuildIdentities                     []struct{ Info struct{ DeviceClass string } }
	}
	if _, err = plist.Unmarshal(data, &manifest); err != nil {
		return info, err
	}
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
	var names []string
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
		names = append(names, rel)
		if len(names) > 65536 {
			return errors.New("too many extracted firmware entries")
		}
		return nil
	})
	if err != nil {
		return 0, "", err
	}
	sort.Strings(names)
	h := sha256.New()
	var total int64
	for _, name := range names {
		n, hash, err := digestFile(ctx, filepath.Join(directory, name))
		if err != nil {
			return total, "", err
		}
		total += n
		fmt.Fprintf(h, "%s\x00%d\x00%s\n", filepath.ToSlash(name), n, hash)
	}
	return total, hex.EncodeToString(h.Sum(nil)), nil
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
