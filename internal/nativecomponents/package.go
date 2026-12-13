// Package nativecomponents installs pinned host tools and boot ROMs for native
// device preparation. Component downloads share the verified resumable cache.
package nativecomponents

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/Kuddev/sinapis/internal/store"
)

const (
	receiptName           = ".sinapis-component.json"
	maxFiles              = 8192
	maxFileBytes    int64 = 1 << 30
	maxPackageBytes int64 = 2 << 30
)

// Source is either a ZIP archive or one named file. ZIPEntry selects the runtime
// ZIP inside a build artifact that also carries matching source archives.
type Source struct {
	Artifact store.Artifact `json:"artifact"`
	ZIPEntry string         `json:"zip_entry,omitempty"`
	File     string         `json:"file,omitempty"`
}

type Package struct {
	ID       string   `json:"id"`
	Platform string   `json:"platform"`
	Sources  []Source `json:"sources"`
	Required []string `json:"required"`
}

func (p Package) key() (string, error) {
	if p.ID == "" || len(p.ID) > 64 || strings.Trim(p.ID, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
		return "", errors.New("invalid native component ID")
	}
	if p.Platform != "windows-amd64" && p.Platform != "linux-amd64" && p.Platform != "linux-arm64" {
		return "", errors.New("unsupported native component platform")
	}
	if len(p.Sources) == 0 || len(p.Sources) > 32 || len(p.Required) == 0 || len(p.Required) > maxFiles {
		return "", errors.New("native component needs bounded sources and required files")
	}
	for _, s := range p.Sources {
		if err := s.Artifact.Validate(); err != nil {
			return "", err
		}
		if s.Artifact.Size <= 0 || s.Artifact.Size > maxFileBytes {
			return "", errors.New("native component source needs a pinned size up to 1 GiB")
		}
		if s.File != "" && s.ZIPEntry != "" {
			return "", errors.New("component source cannot be both a file and a nested ZIP")
		}
		for _, name := range []string{s.File, s.ZIPEntry} {
			if name != "" && !safeName(name) {
				return "", fmt.Errorf("invalid component source path %q", name)
			}
		}
	}
	for _, name := range p.Required {
		if !safeName(name) {
			return "", fmt.Errorf("invalid required component path %q", name)
		}
	}
	data, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

// Apply Windows filename rules on every host so a Linux-checked package has the
// same layout when installed on Windows. os.Root also confines filesystem I/O.
func safeName(name string) bool {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00\r\n<>\"|?*") || strings.EqualFold(name, receiptName) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.TrimRight(part, " .") != part {
			return false
		}
		base, _, _ := strings.Cut(strings.ToUpper(part), ".")
		switch base {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return false
		}
		if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '0' && base[3] <= '9' {
			return false
		}
	}
	return true
}
