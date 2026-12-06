package catalog

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func validateAppleURL(value string) error {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return errors.New("固件地址必须是无认证、无查询的 Apple HTTPS 地址")
	}
	if strings.ToLower(u.Hostname()) != "updates.cdn-apple.com" || (u.Port() != "" && u.Port() != "443") {
		return errors.New("固件地址不在已核实的 Apple 更新域名内")
	}
	if !strings.HasSuffix(u.Path, "_Restore.ipsw") && !strings.HasPrefix(u.Path, "/private-cloud-compute/") {
		return errors.New("固件地址不是已核实的 IPSW 或 PCC 下载路径")
	}
	return nil
}

// ValidateImageURL applies the same origin policy during preparation downloads.
func ValidateImageURL(value string) error { return validateAppleURL(value) }

func (c *Client) get(ctx context.Context, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	response, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("读取固定上游目录：%w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("读取固定上游目录：HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxSourceBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxSourceBytes {
		return nil, errors.New("固件目录超过 1 MiB 上限")
	}
	return body, nil
}

func (c *Client) head(ctx context.Context, address string) Image {
	image := Image{URL: address, Bytes: -1, Checksum: ChecksumMissing}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, address, nil)
	if err != nil {
		image.MetadataError = err.Error()
		return image
	}
	response, err := c.http.Do(req)
	if err != nil {
		image.MetadataError = err.Error()
		return image
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		image.MetadataError = fmt.Sprintf("Apple 元数据返回 HTTP %d", response.StatusCode)
		return image
	}
	if length := response.Header.Get("Content-Length"); length != "" {
		n, err := strconv.ParseInt(length, 10, 64)
		if err != nil || n < 0 {
			image.MetadataError = "Apple 元数据的 Content-Length 无效"
		} else {
			image.Bytes = n
		}
	}
	hash, err := responseDigest(response.Header)
	if err != nil {
		image.MetadataError = err.Error()
	} else if hash != "" {
		image.SHA256, image.Checksum = hash, ChecksumProvided
	}
	return image
}

func responseDigest(header http.Header) (string, error) {
	found := ""
	for _, name := range []string{"Content-Digest", "Digest"} {
		for _, line := range header.Values(name) {
			for _, part := range strings.Split(line, ",") {
				algorithm, encoded, ok := strings.Cut(strings.TrimSpace(part), "=")
				if !ok || strings.ToLower(algorithm) != "sha-256" {
					continue
				}
				if name == "Content-Digest" {
					if !strings.HasPrefix(encoded, ":") || !strings.HasSuffix(encoded, ":") {
						return "", errors.New("Apple Content-Digest 的 SHA-256 格式无效")
					}
					encoded = strings.TrimSuffix(strings.TrimPrefix(encoded, ":"), ":")
				}
				digest, err := base64.StdEncoding.DecodeString(encoded)
				if err != nil || len(digest) != 32 {
					return "", errors.New("Apple 元数据的 SHA-256 长度无效")
				}
				value := hex.EncodeToString(digest)
				if found != "" && found != value {
					return "", errors.New("Apple 元数据包含冲突的 SHA-256")
				}
				found = value
			}
		}
	}
	return found, nil
}
