// Package vm stores VM definitions and explicit lifecycle states.
package vm

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/guest"
)

type Spec struct {
	System    string    `json:"system,omitempty"`
	Version   string    `json:"version,omitempty"`
	Model     string    `json:"model,omitempty"`
	CPUs      int       `json:"cpus,omitempty"`
	MemoryGiB int       `json:"memory_gib,omitempty"`
	DiskGiB   int       `json:"disk_gib,omitempty"`
	DisplayHz int       `json:"display_hz,omitempty"`
	Endpoint  string    `json:"endpoint,omitempty"`
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Engine    string    `json:"engine"`
	Directory string    `json:"directory"`
	Runtime   string    `json:"runtime"`
	CID       uint32    `json:"cid"`
	Created   time.Time `json:"created"`
}

type Record struct {
	Spec
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
	Log    string `json:"log"`
}

var validID = regexp.MustCompile(`^[a-f0-9]{32}$`)

func DefaultRoot() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "sinapis"), nil
}

func (s Spec) Validate() error {
	if s.Endpoint != "" {
		client, err := guest.New(s.Endpoint)
		if err != nil {
			return err
		}
		client.Close()
	}
	if s.ID != "" && !validID.MatchString(s.ID) {
		return errors.New("无效的 VM id")
	}
	if strings.TrimSpace(s.Name) == "" || len(s.Name) > 128 || strings.ContainsAny(s.Name, "\r\n\x00") {
		return errors.New("设备名称应为 1 至 128 字符")
	}
	if s.Engine != "sinapis-ios" && s.Engine != "vphone-linux" && s.Engine != "vphone-cli" {
		return errors.New("当前只实现 vphone-linux 与 vphone-cli 引擎")
	}
	if s.System != "" && s.System != "ios" && s.System != "macos" && s.System != "android" && s.System != "windows" && s.System != "linux" {
		return errors.New("未知客体系统")
	}
	if s.CPUs < 0 || s.CPUs > 64 || s.MemoryGiB < 0 || s.MemoryGiB > 128 || s.DiskGiB < 0 || s.DiskGiB > 2048 || s.DisplayHz < 0 || s.DisplayHz > 240 {
		return errors.New("设备资源参数超出范围")
	}
	if !filepath.IsAbs(s.Directory) || !filepath.IsAbs(s.Runtime) {
		return errors.New("VM 与运行时必须使用绝对路径")
	}
	if strings.ContainsAny(s.Directory+s.Runtime, ",\r\n\x00") {
		return errors.New("上游 QEMU 参数不支持路径中的逗号或控制字符")
	}
	if s.CID < 3 || s.CID == ^uint32(0) {
		return errors.New("VM CID 必须介于 3 和 4294967294")
	}
	return nil
}

type Library struct{ Root string }

func (l Library) Directory(id string) (string, error) {
	if !validID.MatchString(id) {
		return "", errors.New("无效的 VM id")
	}
	return filepath.Join(l.Root, "machines", id), nil
}
func (l Library) Read(id string) (Spec, error) {
	var spec Spec
	dir, err := l.Directory(id)
	if err != nil {
		return spec, err
	}
	f, err := os.Open(filepath.Join(dir, "vm.json"))
	if err != nil {
		return spec, err
	}
	defer f.Close()
	err = json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(&spec)
	if err != nil {
		return spec, err
	}
	if spec.ID != id {
		return spec, errors.New("设备定义中的 id 与目录不一致")
	}
	return spec, spec.Validate()
}
func (l Library) List() ([]Spec, error) {
	entries, err := os.ReadDir(filepath.Join(l.Root, "machines"))
	if errors.Is(err, os.ErrNotExist) {
		return []Spec{}, nil
	}
	if err != nil {
		return nil, err
	}
	result := []Spec{}
	for _, e := range entries {
		if !e.IsDir() || !validID.MatchString(e.Name()) {
			continue
		}
		spec, err := l.Read(e.Name())
		if err != nil {
			return nil, err
		}
		result = append(result, spec)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Created.Before(result[j].Created) })
	return result, nil
}

// Create registers an already provisioned bundle; it never creates firmware or a disk.
func (l Library) Create(spec Spec) (Spec, error) {
	if spec.CID == 0 {
		spec.CID = 3
	}
	if err := spec.Validate(); err != nil {
		return spec, err
	}
	if err := os.MkdirAll(l.Root, 0700); err != nil {
		return spec, err
	}
	lock, err := filelock.Acquire(filepath.Join(l.Root, "library.lock"))
	if err != nil {
		return spec, err
	}
	defer lock.Close()
	for _, field := range []*string{&spec.Directory, &spec.Runtime} {
		canonical, err := filepath.EvalSymlinks(*field)
		if err != nil {
			return spec, err
		}
		*field = canonical
	}
	if err := spec.Validate(); err != nil {
		return spec, err
	}
	list, err := l.List()
	if err != nil {
		return spec, err
	}
	for _, existing := range list {
		if existing.Name == spec.Name {
			return spec, errors.New("设备名称已存在，请使用另一个名称")
		}
		if existing.Directory == spec.Directory {
			return spec, errors.New("此 VM 目录已在资料库中")
		}
		if existing.CID == spec.CID {
			return spec, fmt.Errorf("CID %d 已用于 %s；请指定不同的 --cid", spec.CID, existing.Name)
		}
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return spec, err
	}
	spec.ID = hex.EncodeToString(id[:])
	spec.Created = time.Now().UTC()
	dir, _ := l.Directory(spec.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return spec, err
	}
	data, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return spec, err
	}
	if err := os.WriteFile(filepath.Join(dir, "vm.json"), data, 0600); err != nil {
		return spec, err
	}
	return spec, nil
}
