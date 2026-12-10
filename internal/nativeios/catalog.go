package nativeios

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"

	"github.com/Kuddev/sinapis/internal/catalog"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/provision"
)

// catalogInputs bridges the public wizard selection to the native task. Only
// the shipped, pinned pairing can supply automatic firmware download addresses.
func (d Driver) catalogInputs(r provision.Record) (Inputs, error) {
	v, err := catalog.Resolve(r.Request.System, runtime.GOOS, runtime.GOARCH, r.Request.Model, r.Request.Version)
	if err != nil {
		return Inputs{}, err
	}
	directory := filepath.Join(d.Root, "engines", "sinapis-ios")
	if exe, err := os.Executable(); err == nil {
		// 便携包已经包含 engine/；不能要求用户再复制到配置目录。
		beside := filepath.Join(filepath.Dir(exe), "engine")
		if _, err := os.Stat(engine.NativeExecutable(directory)); errors.Is(err, os.ErrNotExist) {
			if _, err := os.Stat(engine.NativeExecutable(beside)); err == nil {
				directory = beside
			}
		}
	}
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	scale := r.Request.Resources.DisplayScale
	if scale == 0 {
		scale = 1
	}
	return Inputs{Schema: 1, CatalogID: v.ID, Version: v.Version, Model: v.Model, Runtime: directory,
		FirmwareHelper: filepath.Join(directory, "sinapis-firmware"+suffix),
		OpenAVB:        filepath.Join(directory, "OpenAVB.bin"), OpenSEP: filepath.Join(directory, "OpenSEP.bin"),
		IPhone: Image{URL: v.URL}, CloudOS: Image{URL: v.PCC.URL}, Scale: scale, DisplayHz: engine.DefaultDisplayHz}, nil
}

func matchesSelection(p Inputs, r provision.Record) bool {
	if p.Model != r.Request.Model {
		return false
	}
	if p.Version == r.Request.Version {
		return true
	}
	v, err := catalog.Resolve(r.Request.System, runtime.GOOS, runtime.GOARCH, r.Request.Model, r.Request.Version)
	return err == nil && p.Version == v.Version && (p.CatalogID == "" || p.CatalogID == v.ID)
}

func (d Driver) checkSpace(r provision.Record) error {
	check := d.CheckSpace
	if check == nil {
		check = host.RequireDiskSpace
	}
	// 下载与解包在数据目录，恢复盘可另选分区；分别检查，避免只检测 C 盘。
	for _, target := range []struct {
		path string
		gib  uint64
	}{{d.Root, 60}, {r.Request.Directory, 25}} {
		if err := check(target.path, target.gib); err != nil {
			return err
		}
	}
	return nil
}

func checkEngine(directory string) error {
	if _, err := engine.ReadManifest(directory); err != nil {
		return waiting("原生引擎尚未安装完整：%s；请保留安装包中的 engine 目录（%v）", directory, err)
	}
	info, err := os.Stat(engine.NativeExecutable(directory))
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return waiting("原生引擎程序缺失：%s", engine.NativeExecutable(directory))
	}
	return nil
}

// Firmware uses the same proxy as runtime downloads, with a stricter Apple
// origin policy on every redirect. Credentials and arbitrary mirror URLs stay out.
func appleRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("Apple 固件下载重定向过多")
	}
	return catalog.ValidateImageURL(req.URL.String())
}
