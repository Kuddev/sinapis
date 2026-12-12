package nativeios

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/catalog"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/store"
)

// CryptexInputs describes original firmware files, not an installed payload.
type CryptexInputs struct {
	Model    string                       `json:"model"`
	Version  string                       `json:"version"`
	Build    string                       `json:"build"`
	Manifest iosbuild.RemoteExtractedFile `json:"manifest"`
	SystemOS iosbuild.RemoteExtractedFile `json:"system_os"`
	AppOS    iosbuild.RemoteExtractedFile `json:"app_os"`
	Reused   bool                         `json:"reused"`
}

func (c *CryptexInputs) files() []*iosbuild.RemoteExtractedFile {
	return []*iosbuild.RemoteExtractedFile{&c.Manifest, &c.SystemOS, &c.AppOS}
}

// Hashes of the original ZIP members, derived from the full IPSW verified
// against Apple's SHA-256. The BuildManifest digest for SystemOS does not
// hash the complete AEA container. See docs/arch/native-guest-preparation.md.
func cryptex23G90() CryptexInputs {
	return CryptexInputs{
		Model: "iPhone17,3", Version: "26.6.2", Build: "23G90",
		Manifest: iosbuild.RemoteExtractedFile{Name: "BuildManifest.plist", Bytes: 866156,
			SHA256: "41fc86969f95782fb51b43f0aa1c03749c3e4a457f4fda1e591513ddfcb23c2a"},
		SystemOS: iosbuild.RemoteExtractedFile{Name: "094-95368-092.dmg.aea", Bytes: 2013265920,
			SHA256: "c6b2bcfd6bc5bec00e84f84cedc1fab0f9dda30307522f30103a26cf9c91486e"},
		AppOS: iosbuild.RemoteExtractedFile{Name: "094-96441-094.dmg", Bytes: 14680064,
			SHA256: "a2feda1141c5ee58eb0fd75660b95a3ba69b52c95f2ecf2eaa2dc4a14bf7ec2b"},
	}
}

// FetchCryptex reuses either an original or a merged restore tree in place.
// A new directory is published only after all three files match the pins.
func FetchCryptex(ctx context.Context, version, directory string, progress func(string, int64, int64)) (CryptexInputs, error) {
	want := cryptex23G90()
	if version != want.Version || !absolute(directory) {
		return CryptexInputs{}, errors.New("Cryptex 准备需要 iOS 26.6.2 和绝对目录")
	}
	v, err := catalog.Resolve("ios", "linux", "amd64", want.Model, version)
	if err != nil || v.Build != want.Build {
		return CryptexInputs{}, errors.New("内置固件与 Cryptex 版本不一致")
	}
	cache, err := store.New(filepath.Dir(directory), "")
	if err != nil {
		return CryptexInputs{}, err
	}
	defer cache.Close()
	cache.Client.CheckRedirect = appleRedirect
	return want.fetch(ctx, cache.Client, v.URL, filepath.Clean(directory), progress)
}

func (c CryptexInputs) verifyTree(ctx context.Context, directory string) (CryptexInputs, error) {
	var empty CryptexInputs
	if _, err := os.Lstat(filepath.Join(directory, "iPhone-BuildManifest.plist")); err == nil {
		c.Manifest.Name = "iPhone-BuildManifest.plist"
	} else if !errors.Is(err, os.ErrNotExist) {
		return empty, err
	}
	for _, file := range c.files() {
		file.Path = filepath.Join(directory, file.Name)
		info, err := os.Lstat(file.Path)
		if err != nil {
			return empty, err
		}
		if !info.Mode().IsRegular() || info.Size() != file.Bytes {
			return empty, fmt.Errorf("Cryptex 文件类型或长度不符：%s", file.Name)
		}
		n, sum, err := digestFile(ctx, file.Path)
		if err != nil {
			return empty, err
		}
		if n != file.Bytes || sum != file.SHA256 {
			return empty, fmt.Errorf("Cryptex 文件摘要不符：%s", file.Name)
		}
	}
	c.Reused = true
	return c, nil
}

func (c CryptexInputs) fetch(ctx context.Context, client *http.Client, url, directory string, progress func(string, int64, int64)) (CryptexInputs, error) {
	var empty CryptexInputs
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if info, err := os.Lstat(directory); err == nil {
		if !info.IsDir() {
			return empty, errors.New("Cryptex 目标不是普通目录")
		}
		return c.verifyTree(ctx, directory)
	} else if !errors.Is(err, os.ErrNotExist) {
		return empty, err
	}
	parent := filepath.Dir(directory)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return empty, err
	}
	lock, err := filelock.Acquire(directory + ".cryptex.lock")
	if err != nil {
		return empty, err
	}
	defer lock.Close()
	if _, err := os.Lstat(directory); !errors.Is(err, os.ErrNotExist) {
		return empty, errors.New("Cryptex 目标已变化，请重新检查目录")
	}
	z, err := iosbuild.OpenRemoteZIP(ctx, client, url)
	if err != nil {
		return empty, err
	}
	if !z.CanResume() {
		return empty, errors.New("Cryptex 分片下载需要强 ETag")
	}
	info, err := z.Inspect(c.Model, "d47ap")
	if err != nil {
		return empty, err
	}
	if info.Build != c.Build || info.Version != c.Version {
		return empty, errors.New("远端固件与 Cryptex 版本不一致")
	}
	selected := make(map[string]*iosbuild.RemoteExtractedFile)
	for _, f := range c.files() {
		f.Path = filepath.Join(directory, f.Name)
		selected[f.Name] = f
	}
	found := 0
	for _, entry := range z.Reader.File {
		if want := selected[entry.Name]; want != nil {
			if !entry.Mode().IsRegular() || entry.UncompressedSize64 != uint64(want.Bytes) {
				return empty, fmt.Errorf("远端 Cryptex 条目不符：%s", entry.Name)
			}
			found++
		}
	}
	if found != len(selected) {
		return empty, errors.New("固件缺少所需的 Cryptex 条目")
	}
	stage, err := os.MkdirTemp(parent, ".cryptex-")
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(stage)
	parts := directory + ".cryptex.ranges"
	files, err := z.ExtractSelected(ctx, stage, func(name string) bool { return selected[name] != nil },
		iosbuild.RemoteExtractOptions{
			ResumeDir: parts, Concurrency: 2, Progress: progress,
			CheckSpace: func(n uint64) error { return host.RequireDiskBytes(stage, n+(16<<20)) },
		})
	if err != nil {
		return empty, err
	}
	for _, file := range files {
		want := selected[file.Name]
		if want == nil || file.Bytes != want.Bytes || file.SHA256 != want.SHA256 {
			return empty, fmt.Errorf("下载的 Cryptex 文件摘要不符：%s", file.Name)
		}
		delete(selected, file.Name)
	}
	if len(selected) != 0 {
		return empty, errors.New("Cryptex 文件集不完整")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := os.Rename(stage, directory); err != nil {
		return empty, err
	}
	_ = os.Remove(parts)
	return c, nil
}
