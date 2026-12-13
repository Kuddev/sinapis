// Package vm stores versioned VM packages and explicit lifecycle state.
package vm

import (
	"errors"
	"github.com/Kuddev/sinapis/internal/guest"
	"path/filepath"
	"strings"
	"time"
)

type Spec struct {
	Build        string    `json:"build,omitempty"`
	Updated      time.Time `json:"updated"`
	MemoryMB     int       `json:"memory_mb,omitempty"`
	Disks        []Disk    `json:"disks,omitempty"`
	LegacyID     string    `json:"legacy_id,omitempty"`
	LegacySHA256 string    `json:"legacy_sha256,omitempty"`
	System       string    `json:"system,omitempty"`
	Version      string    `json:"version,omitempty"`
	Model        string    `json:"model,omitempty"`
	CPUs         int       `json:"cpus,omitempty"`
	MemoryGiB    int       `json:"memory_gib,omitempty"`
	DiskGiB      int       `json:"disk_gib,omitempty"`
	DisplayHz    int       `json:"display_hz,omitempty"`
	Endpoint     string    `json:"endpoint,omitempty"`
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Engine       string    `json:"engine"`
	Directory    string    `json:"directory"`
	Runtime      string    `json:"runtime"`
	CID          uint32    `json:"cid"`
	Created      time.Time `json:"created"`
}

type Record struct {
	Spec
	DiskUsage
	MemoryBudget MemoryBudget `json:"memory_budget,omitzero"`
	State        string       `json:"state"`
	Detail       string       `json:"detail,omitempty"`
	Log          string       `json:"log"`
	GuestReady   bool         `json:"guest_ready,omitempty"`
	Accelerator  string       `json:"accelerator,omitempty"`
}

func (s Spec) Validate() error {
	if s.Endpoint != "" {
		client, err := guest.New(s.Endpoint)
		if err != nil {
			return err
		}
		client.Close()
	}
	if s.ID != "" && !ValidID(s.ID) && !legacyID.MatchString(s.ID) {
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
	if s.MemoryMB < 0 || s.MemoryMB > 128*1024 {
		return errors.New("RAM MB outside supported limits")
	}
	return validateDisks(s.Disks)
}
