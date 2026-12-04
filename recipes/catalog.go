// Package recipes embeds version-pinned runtime downloads. Guest firmware is resolved separately.
package recipes

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Kuddev/sinapis/internal/store"
	"github.com/pelletier/go-toml/v2"
)

//go:embed *.toml
var builtin embed.FS

type Recipe struct {
	ID        string           `toml:"id" json:"id"`
	Name      string           `toml:"name" json:"name"`
	Kind      string           `toml:"kind" json:"kind"`
	Host      string           `toml:"host" json:"host"`
	Arch      string           `toml:"arch" json:"arch"`
	Note      string           `toml:"note" json:"note"`
	Artifacts []store.Artifact `toml:"artifacts" json:"artifacts"`
}

func Decode(reader io.Reader) (Recipe, error) {
	var r Recipe
	data, err := io.ReadAll(io.LimitReader(reader, 1<<20+1))
	if err != nil {
		return r, err
	}
	if len(data) > 1<<20 {
		return r, errors.New("配方超过 1 MiB 上限")
	}
	decoder := toml.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&r); err != nil {
		return r, fmt.Errorf("解析 TOML 配方：%w", err)
	}
	if r.ID == "" || r.Name == "" || len(r.Artifacts) == 0 {
		return r, errors.New("配方缺少 id、name 或 artifacts")
	}
	seen := map[string]bool{}
	for _, a := range r.Artifacts {
		if a.ID == "" || seen[a.ID] {
			return r, errors.New("下载条目的 id 缺少或重复")
		}
		seen[a.ID] = true
		if err := a.Validate(); err != nil {
			return r, fmt.Errorf("条目 %s：%w", a.ID, err)
		}
	}
	return r, nil
}

func List() ([]Recipe, error) {
	entries, err := builtin.ReadDir(".")
	if err != nil {
		return nil, err
	}
	var result []Recipe
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".toml") {
			continue
		}
		f, err := builtin.Open(entry.Name())
		if err != nil {
			return nil, err
		}
		r, err := Decode(f)
		f.Close()
		if err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, nil
}

func Get(id string) (Recipe, error) {
	list, err := List()
	if err != nil {
		return Recipe{}, err
	}
	for _, r := range list {
		if r.ID == id {
			return r, nil
		}
	}
	return Recipe{}, fmt.Errorf("未找到内置配方 %q", id)
}

func ReadFile(path string) (Recipe, error) {
	f, err := os.Open(path)
	if err != nil {
		return Recipe{}, err
	}
	defer f.Close()
	return Decode(f)
}
