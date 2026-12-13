// Package nativeios executes native iOS preparation through the daemon task API.
package nativeios

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/catalog"
	"github.com/Kuddev/sinapis/internal/store"
)

// Inputs names previously installed native components and the selected firmware.
// Local IPSWs may have no published digest; their observed digest is retained
// separately. Pinned objects require an independently supplied SHA-256.
type Inputs struct {
	CatalogID             string         `json:"catalog_id,omitempty"`
	Schema                int            `json:"schema"`
	Version               string         `json:"version"`
	Model                 string         `json:"model"`
	Runtime               string         `json:"runtime"`
	FirmwareHelper        string         `json:"firmware_helper"`
	RestoreHelper         string         `json:"restore_helper,omitempty"`
	APFSHelper            string         `json:"apfs_helper,omitempty"`
	PreparedRestore       string         `json:"prepared_restore,omitempty"`
	GuestInstall          *InstallInputs `json:"guest_install,omitempty"`
	GuestInstallPin       *installPin    `json:"guest_install_pin,omitempty"`
	OpenAVB               string         `json:"open_avb"`
	OpenSEP               string         `json:"open_sep"`
	IPhone                Image          `json:"iphone"`
	CloudOS               Image          `json:"cloudos"`
	Scale                 int            `json:"scale,omitempty"`
	DisplayHz             int            `json:"display_hz,omitempty"`
	RestoreTimeoutSeconds int            `json:"restore_timeout_seconds,omitempty"`
}

type Image struct {
	Path string `json:"path,omitempty"`
	URL  string `json:"url,omitempty"`
	// Directory is a dedicated extracted IPSW staging tree. It is moved into
	// the task workspace for merging and patching; it must share its filesystem.
	Directory string          `json:"directory,omitempty"`
	SHA256    string          `json:"sha256,omitempty"`
	Object    *store.Artifact `json:"object,omitempty"`
}

func readJSON(path string, value any) error {
	return readJSONLimit(path, value, 1<<20)
}

func readJSONLimit(path string, value any, limit int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return errors.New("native preparation document must be a bounded regular file")
	}
	return decodeJSON(io.LimitReader(f, limit+1), value)
}

func decodeJSON(r io.Reader, value any) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("extra native preparation document content")
	}
	return nil
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".preparation-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(data, '\n')); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return replace(f.Name(), path)
}

func absolute(path string) bool {
	return filepath.IsAbs(path) && !strings.ContainsAny(path, "\x00\r\n,")
}

func (p Inputs) validate() error {
	if p.Schema != 1 || p.Model != "iPhone17,3" || p.Version == "" {
		return errors.New("native preparation requires schema 1 and an explicit iPhone17,3 version")
	}
	paths := []string{p.Runtime, p.OpenAVB, p.OpenSEP}
	if p.PreparedRestore == "" {
		paths = append(paths, p.FirmwareHelper)
	} else {
		if !absolute(p.PreparedRestore) || p.FirmwareHelper != "" || p.IPhone != (Image{}) || p.CloudOS != (Image{}) {
			return errors.New("prepared_restore requires a dedicated absolute tree and replaces firmware_helper, iphone and cloudos inputs")
		}
	}
	for _, path := range paths {
		if !absolute(path) {
			return errors.New("native component paths must be absolute")
		}
	}
	if p.RestoreHelper != "" && !absolute(p.RestoreHelper) {
		return errors.New("native restore helper path must be absolute")
	}
	if p.APFSHelper != "" && !absolute(p.APFSHelper) {
		return errors.New("native APFS helper path must be absolute")
	}
	if p.GuestInstall != nil {
		if err := p.GuestInstall.validate(); err != nil {
			return err
		}
		if p.RestoreHelper == "" {
			return errors.New("guest installation requires the native restore helper")
		}
	}
	if p.GuestInstallPin != nil && p.GuestInstall == nil {
		return errors.New("guest installation pin requires installation inputs")
	}
	if p.RestoreTimeoutSeconds < 0 || p.RestoreTimeoutSeconds > 24*60*60 {
		return errors.New("native restore timeout must be at most 24 hours")
	}
	for _, image := range []Image{p.IPhone, p.CloudOS} {
		if p.PreparedRestore != "" {
			break
		}
		choices := 0
		if image.Path != "" {
			choices++
		}
		if image.Directory != "" {
			choices++
		}
		if image.Object != nil {
			choices++
		}
		if image.URL != "" {
			choices++
			if err := catalog.ValidateImageURL(image.URL); err != nil {
				return err
			}
		}
		if choices != 1 {
			return errors.New("firmware must select one IPSW, staging directory, Apple source or pinned download object")
		}
		if image.Path != "" && !absolute(image.Path) {
			return errors.New("local IPSW path must be absolute")
		}
		if image.Directory != "" && (!absolute(image.Directory) || image.SHA256 != "") {
			return errors.New("extracted staging needs an absolute directory; archive SHA-256 cannot authenticate an extracted tree")
		}
		if image.SHA256 != "" {
			if raw, err := hex.DecodeString(image.SHA256); err != nil || len(raw) != sha256.Size {
				return errors.New("invalid IPSW SHA-256")
			}
		}
		if image.Object != nil {
			if err := image.Object.Validate(); err != nil {
				return err
			}
			if image.SHA256 != "" && !strings.EqualFold(image.SHA256, image.Object.SHA256) {
				return errors.New("firmware download hashes disagree")
			}
		}
	}
	if p.Scale < 1 || p.Scale > 3 || p.DisplayHz < 30 || p.DisplayHz > 240 {
		return errors.New("native display scale or refresh rate is invalid")
	}
	return nil
}

func digestFile(ctx context.Context, path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	return digestOpenFile(ctx, f)
}

func digestOpenFile(ctx context.Context, f *os.File) (int64, string, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, "", err
	}
	if !info.Mode().IsRegular() {
		return 0, "", fmt.Errorf("not a regular file: %s", f.Name())
	}
	h := sha256.New()
	buf := make([]byte, 64<<10)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, "", err
		}
		n, err := f.Read(buf)
		h.Write(buf[:n])
		total += int64(n)
		if err == io.EOF {
			break
		}
		if err != nil {
			return total, "", err
		}
	}
	return total, hex.EncodeToString(h.Sum(nil)), nil
}
