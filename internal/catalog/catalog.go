// Package catalog resolves tested iOS firmware pairings from pinned upstream
// metadata. It lists images; it never downloads or executes firmware.
package catalog

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	LinuxCommit = "5c4e0ec33c0189ee10d484d965848b3b9d37e39f"
	CLICommit   = "36bb0e562c0468aca98451c118eef86b2b7084ea"

	compatibilityURL = "https://raw.githubusercontent.com/YahiaAngelo/vphone-linux/" + LinuxCommit + "/setup/data/compatibility.json"
	firmwareURL      = "https://raw.githubusercontent.com/Lakr233/vphone-cli/" + CLICommit + "/VPhoneKit/VPhoneCoreKit/Firmware/VPhoneFirmwareCatalog.swift"
	maxSourceBytes   = 1 << 20
)

var (
	ErrUnsupportedSystem = errors.New("目录暂时只提供 iOS 固件配方")
	ErrUnsupportedHost   = errors.New("该宿主没有本目录支持的 iOS 置备路径")
	ErrSourceFormat      = errors.New("上游固件目录格式不匹配")
)

type Source interface {
	List(ctx context.Context, system, hostOS, hostArch string) ([]Version, error)
}

type ChecksumState string

const (
	// A CDN URL or ETag is not a firmware checksum.
	ChecksumMissing  ChecksumState = "metadata-missing"
	ChecksumProvided ChecksumState = "sha256-provided"
)

// Image contains metadata obtained from its official Apple HEAD response.
// Bytes is -1 when the server did not provide a length. SHA256 is empty unless
// the server supplied an explicit SHA-256 Digest or Content-Digest.
type Image struct {
	URL           string        `json:"url"`
	SHA256        string        `json:"sha256,omitempty"`
	Bytes         int64         `json:"bytes"`
	Checksum      ChecksumState `json:"checksum"`
	MetadataError string        `json:"metadata_error,omitempty"`
}

// Version is an iPhone restore image plus its required cloudOS image. The
// pairing is an upstream-tested recipe, not a claim that this host is configured
// or that either image has already been verified locally.
type Version struct {
	Image
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Model       string `json:"model"`
	ModelName   string `json:"model_name"`
	Build       string `json:"build"`
	Preset      string `json:"preset"`
	Recommended bool   `json:"recommended"`
	Runtime     string `json:"runtime"`
	RequiresWSL bool   `json:"requires_wsl"`
	PCC         Image  `json:"pcc"`
	PCCName     string `json:"pcc_name"`
	PCCBuild    string `json:"pcc_build"`
	LinuxSource string `json:"linux_source_commit"`
	CLISource   string `json:"cli_source_commit"`
}

// DownloadBytes reports the total only when both image lengths are known.
func (v Version) DownloadBytes() (int64, bool) {
	if v.Bytes < 0 || v.PCC.Bytes < 0 || v.Bytes > (1<<63-1)-v.PCC.Bytes {
		return -1, false
	}
	return v.Bytes + v.PCC.Bytes, true
}

type Client struct{ http *http.Client }

// New retains the supplied transport (for a configured proxy or tests) while
// bounding requests and validating every redirect. nil uses Go's default HTTP
// transport. The client can be reused across list requests.
func New(client *http.Client) *Client {
	if client == nil {
		client = &http.Client{}
	}
	copy := *client
	if copy.Timeout <= 0 || copy.Timeout > 20*time.Second {
		copy.Timeout = 20 * time.Second
	}
	priorRedirect := copy.CheckRedirect
	copy.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("固件元数据重定向过多")
		}
		if len(via) == 0 {
			return errors.New("缺少重定向来源")
		}
		original := via[0].URL.String()
		if original == compatibilityURL || original == firmwareURL {
			if req.URL.String() != original {
				return errors.New("固定源码目录不接受重定向")
			}
		} else if err := validateAppleURL(req.URL.String()); err != nil {
			return err
		}
		if priorRedirect != nil {
			return priorRedirect(req, via)
		}
		return nil
	}
	return &Client{http: &copy}
}

func List(ctx context.Context, system, hostOS, hostArch string) ([]Version, error) {
	return New(nil).List(ctx, system, hostOS, hostArch)
}

func (c *Client) List(ctx context.Context, system, hostOS, hostArch string) ([]Version, error) {
	mac, err := supportedHost(system, hostOS, hostArch)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// 两份固定源码互不依赖，并发读取避免将网络延迟相加。
	var compatibility, firmware []byte
	var compatibilityErr, firmwareErr error
	var sources sync.WaitGroup
	sources.Add(2)
	go func() { defer sources.Done(); compatibility, compatibilityErr = c.get(ctx, compatibilityURL) }()
	go func() { defer sources.Done(); firmware, firmwareErr = c.get(ctx, firmwareURL) }()
	sources.Wait()
	if err := errors.Join(compatibilityErr, firmwareErr); err != nil {
		return nil, err
	}
	versions, err := parseSources(compatibility, firmware, mac)
	if err != nil {
		return nil, err
	}
	configureHost(versions, hostOS, mac)
	versions, err = c.Metadata(ctx, versions)
	sortVersions(versions)
	return versions, err
}

func supportedHost(system, hostOS, hostArch string) (bool, error) {
	if system != "ios" {
		return false, ErrUnsupportedSystem
	}
	mac := hostOS == "darwin" && hostArch == "arm64"
	linux := (hostOS == "linux" || hostOS == "windows") && hostArch == "amd64"
	if !mac && !linux {
		return false, fmt.Errorf("%w：%s/%s", ErrUnsupportedHost, hostOS, hostArch)
	}
	return mac, nil
}

func configureHost(versions []Version, hostOS string, mac bool) {
	for i := range versions {
		versions[i].Runtime = "vphone-linux"
		versions[i].RequiresWSL = hostOS == "windows"
		if mac {
			versions[i].Runtime = "vphone-cli"
		}
	}
}

// Metadata probes sizes and published digests without re-fetching the support
// matrix. Callers can keep displaying their already available choices.
func (c *Client) Metadata(ctx context.Context, versions []Version) ([]Version, error) {
	versions = append([]Version(nil), versions...)
	// Shared cloudOS images are probed once. Four concurrent HEAD requests keep
	// a slow CDN from serially delaying every choice in the wizard.
	images := make(map[string]Image)
	for _, version := range versions {
		images[version.URL] = version.Image
		images[version.PCC.URL] = version.PCC
	}
	var mu sync.Mutex
	var wait sync.WaitGroup
	slots := make(chan struct{}, 4)
	urls := make([]string, 0, len(images))
	for url := range images {
		urls = append(urls, url)
	}
	for _, url := range urls {
		wait.Add(1)
		go func() {
			defer wait.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				return
			}
			image := c.head(ctx, url)
			mu.Lock()
			images[url] = image
			mu.Unlock()
		}()
	}
	wait.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for i := range versions {
		versions[i].Image = images[versions[i].URL]
		versions[i].PCC = images[versions[i].PCC.URL]
	}
	return versions, nil
}

func sortVersions(versions []Version) {
	sort.SliceStable(versions, func(i, j int) bool {
		if versions[i].Recommended != versions[j].Recommended {
			return versions[i].Recommended
		}
		return strings.Compare(versions[i].ID, versions[j].ID) < 0
	})
}
